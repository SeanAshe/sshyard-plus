package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func batchTestSetup(t *testing.T) (*App, *conn, *dispatchPump) {
	t.Helper()
	pump := newDispatchPump()
	cn := &conn{fs: newFilesState(nil)}
	t.Cleanup(cn.fs.close)
	return &App{p: Platform{Post: pump.post}}, cn, pump
}

func trackedCopy(t *testing.T, fs *filesState, name string) *extEdit {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ed := &extEdit{name: name, remote: "/" + name, local: filepath.Join(t.TempDir(), name), ctx: ctx, cancel: cancel}
	sample, err := seedExternalCopy(ctx, ed.local, []byte("server"))
	if err != nil {
		t.Fatal(err)
	}
	ed.ver.Sum = sample.sum
	ed.acceptCopy(sample)
	fs.edits = append(fs.edits, ed)
	return ed
}

func TestExternalEditGroupsAndAttention(t *testing.T) {
	a, cn, _ := batchTestSetup(t)
	fs := cn.fs
	synced := trackedCopy(t, fs, "synced")
	opening := trackedCopy(t, fs, "opening")
	opening.state = extOpening
	launch := trackedCopy(t, fs, "launch")
	launch.launching = true
	skipped := trackedCopy(t, fs, "skipped")
	write(t, skipped.local, "local save")
	pollExternalSave(t, a, cn, skipped, time.Now())
	a.extSkip(cn, skipped)
	upload := trackedCopy(t, fs, "upload")
	upload.state = extUploading
	changed := trackedCopy(t, fs, "changed")
	changed.state = extChanged
	other := trackedCopy(t, fs, "other")
	g := fs.groupExternalEdits()
	if !slices.Equal(g.synced, []*extEdit{synced, other}) || !slices.Equal(g.active, []*extEdit{opening, launch, skipped, upload, changed}) {
		t.Fatal("only confirmed copies should be grouped, preserving both orders")
	}
	if n, urgent := fs.externalAttention(); n != 0 || urgent {
		t.Fatal("activity alone should not request attention")
	}
	changed.ask = true
	if n, urgent := fs.externalAttention(); n != 1 || urgent {
		t.Fatal("a save awaiting approval should count once")
	}
	upload.state, opening.state = extConflict, extFailed
	if n, urgent := fs.externalAttention(); n != 3 || !urgent {
		t.Fatal("conflicts and failures should each request attention")
	}
	a.askExtStop(cn, skipped)
	if !skipped.skippedUpload() || fs.extView.stop != skipped || !fs.extView.stopOpen || skipped.unsynced() {
		t.Fatal("skipped edits need explicit deletion but must not reopen the pane-close prompt")
	}
}

func TestExternalBatchStopKeepsUnconfirmed(t *testing.T) {
	a, cn, pump := batchTestSetup(t)
	fs := cn.fs
	safe := trackedCopy(t, fs, "safe")
	changed := trackedCopy(t, fs, "changed")
	upload := trackedCopy(t, fs, "upload")
	reopened := trackedCopy(t, fs, "reopened")
	replaced := trackedCopy(t, fs, "replaced")
	skipped := trackedCopy(t, fs, "skipped")
	write(t, skipped.local, "no upload")
	pollExternalSave(t, a, cn, skipped, time.Now())
	a.extSkip(cn, skipped)
	fs.askStopSynced()
	batch := fs.extView.batch
	if batch == nil || !batch.open || len(batch.copies) != 5 || safe.ctx.Err() != nil {
		t.Fatal("the confirmation should snapshot only the eligible edits without touching them")
	}
	added := trackedCopy(t, fs, "added")
	upload.state = extUploading
	reopened.acceptCopy(reopened.observed)
	fs.untrackExternalEdit(replaced)
	newCopy := trackedCopy(t, fs, "replaced")
	// An editor can preserve both size and mtime. Watcher metadata alone
	// would miss this save.
	write(t, changed.local, "saving")
	stamp := changed.baseline.info.ModTime()
	if err := os.Chtimes(changed.local, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	a.stopSynced(cn, batch)
	waitExternal(t, pump, func() bool { return !fs.extView.stopping })
	if batch.removed != 1 || safe.ctx.Err() == nil || fs.externalEdit(safe.remote) != nil {
		t.Fatal("did not stop exactly the confirmed, still-synced copy")
	}
	for _, ed := range []*extEdit{changed, upload, reopened, newCopy, skipped, added} {
		if fs.externalEdit(ed.remote) != ed || ed.ctx.Err() != nil || read(ed.local) == "" {
			t.Fatalf("lost an unconfirmed edit %q", ed.name)
		}
	}
	if read(changed.local) != "saving" || changed.state != extChanged || !changed.unsynced() {
		t.Fatal("the unseen save must remain protected on close")
	}
}

func TestExternalBatchStopRechecksAfterRead(t *testing.T) {
	for _, action := range []string{"save", "launch", "missing", "failed", "stale", "attributes"} {
		t.Run(action, func(t *testing.T) {
			a, cn, pump := batchTestSetup(t)
			fs := cn.fs
			ed := trackedCopy(t, fs, "notes")
			fs.askStopSynced()
			batch := fs.extView.batch
			a.stopSynced(cn, batch)
			select {
			case done := <-pump.work:
				switch action {
				case "save":
					write(t, ed.local, "a save after hashing")
				case "attributes":
					if err := os.Chmod(ed.local, 0o400); err != nil {
						t.Fatal(err)
					}
				case "launch":
					ed.launching = true
				case "missing":
					if err := os.Remove(ed.local); err != nil {
						t.Fatal(err)
					}
				case "failed":
					ed.state = extFailed
				case "stale":
					ed.acceptCopy(ed.observed)
				}
				done()
			case <-time.After(5 * time.Second):
				t.Fatal("missing copy check callback")
			}
			if fs.externalEdit(ed.remote) != ed || ed.ctx.Err() != nil || batch.removed != 0 || fs.extView.stopping {
				t.Fatal("a stale check stopped the edit")
			}
			if action == "attributes" {
				if !ed.unsynced() || ed.synced() {
					t.Fatal("an unverified copy should prevent closing until rechecked")
				}
				pollExternalSave(t, a, cn, ed, time.Now())
				if ed.unsynced() || !ed.synced() {
					t.Fatal("a fresh read should settle a metadata-only change")
				}
			}
			if action != "missing" && read(ed.local) == "" {
				t.Fatal("a stale check deleted the copy")
			}
		})
	}
}

func TestExternalBatchStopLastCancelsWatcher(t *testing.T) {
	a, cn, pump := batchTestSetup(t)
	fs := cn.fs
	ed := trackedCopy(t, fs, "notes")
	other := filepath.Join(filepath.Dir(ed.local), "other")
	write(t, other, "an editor's separate file")
	a.watchExternalEdits(cn)
	fs.askStopSynced()
	a.stopSynced(cn, fs.extView.batch)
	waitExternal(t, pump, func() bool { return !fs.extView.stopping })
	if len(fs.edits) != 0 || fs.extWatchCancel != nil || ed.ctx.Err() == nil {
		t.Fatal("stopping the last edit left the watcher running")
	}
	if _, err := os.Stat(ed.local); !errors.Is(err, os.ErrNotExist) || read(other) != "an editor's separate file" {
		t.Fatalf("expected only the confirmed file to be removed, stat error %v", err)
	}
}
