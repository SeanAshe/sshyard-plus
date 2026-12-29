package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"time"

	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// Save exactly the copies the user was asked about. Reopening, uploading or
// observing another save invalidates a candidate even if it is synced again.
type extStopBatch struct {
	fs            *filesState
	open          bool
	copies        []extPoll
	next, removed int
}

func (fs *filesState) askStopSynced() {
	if fs.extView.stopping || fs.extView.batch != nil {
		return
	}
	batch := &extStopBatch{fs: fs, open: true}
	for _, ed := range fs.edits {
		if ed.synced() {
			batch.copies = append(batch.copies, extPoll{ed, ed.epoch, ed.observed})
		}
	}
	if len(batch.copies) != 0 {
		fs.extView.batch = batch
	}
}

func (fs *filesState) canStopSynced(p extPoll) bool {
	ed := p.ed
	return fs.externalEdit(ed.remote) == ed && ed.ctx.Err() == nil && ed.epoch == p.epoch &&
		ed.synced() && ed.ver.Sum == p.previous.sum && sameCopyMetadata(ed.baseline.info, p.previous.info)
}

// Check one copy at a time. Always hash it off the UI thread, even if its size
// and timestamp haven't changed. The normal watcher keeps running throughout.
func (a *App) stopSynced(cn *conn, batch *extStopBatch) {
	fs := batch.fs
	if cn.fs != fs {
		fs.extView.stopping = false
		return
	}
	for batch.next < len(batch.copies) {
		p := batch.copies[batch.next]
		batch.next++
		if !fs.canStopSynced(p) {
			continue
		}
		fs.extView.stopping = true
		go a.checkSyncedCopy(cn, batch, p)
		return
	}
	fs.extView.stopping = false
	stopped, skipped := strconv.Itoa(batch.removed), strconv.Itoa(len(batch.copies)-batch.removed)
	a.toastIn(cn, func(m locales.Messages) ui.Toast {
		return ui.Toast{Title: m.ExtStopSyncedResult(stopped, skipped)}
	})
}

// Report an unseen save to the watcher, including changes that a metadata-
// only poll would miss. A failed removal must leave the edit tracked.
func (a *App) checkSyncedCopy(cn *conn, batch *extStopBatch, p extPoll) {
	sample, readErr := readExternalCopy(p.ed.local, nil)
	a.post(func() {
		defer a.stopSynced(cn, batch)
		if cn.fs != batch.fs || !batch.fs.canStopSynced(p) {
			return
		}
		err := readErr
		if err == nil {
			if sample.sum != p.previous.sum || !sameCopyMetadata(sample.info, p.previous.info) {
				a.externalPolled(cn, p, time.Now(), sample, nil)
				return
			}
			err = removeSyncedCopy(p.ed.local, sample.info)
		}
		if err != nil {
			// Leave close protection in place and force a fresh read next poll.
			p.ed.observed.info = nil
			p.ed.epoch++
			a.toastIn(cn, func(m locales.Messages) ui.Toast {
				return ui.Toast{Title: m.ExtStopFailed(shownName(p.ed.name), externalErrorText(m, err)), Type: "error"}
			})
			return
		}
		batch.fs.untrackExternalEdit(p.ed)
		batch.removed++
	})
}

// Check the directory entry again after dispatch. Remove only this file, not
// a sibling an editor may be saving. The pane owns and cleans up the folder.
func removeSyncedCopy(local string, checked os.FileInfo) error {
	root, err := externalCopyRoot(local)
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Base(local)
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	// Compare the full post-read stat as well, including the inode change
	// time where available. An editor can restore the modification time.
	if !sameCopyMetadata(info, checked) || !reflect.DeepEqual(info.Sys(), checked.Sys()) {
		return errExtLocalChanged
	}
	return root.Remove(name)
}
