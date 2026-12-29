package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSplitCurrentDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"returnToFolder":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil || s.SplitCurrentDir || Default().SplitCurrentDir {
		t.Fatalf("splits should default to the host folder, got %v, error %v", s.SplitCurrentDir, err)
	}
	s.SplitCurrentDir = true
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || !got.SplitCurrentDir || got.ReturnToFolder {
		t.Fatalf("split %v, reconnect %v, error %v", got.SplitCurrentDir, got.ReturnToFolder, err)
	}
}

// TestReturnToFolderAndKeepAwake: both default on, also in a settings
// file written before they existed, and keep what was chosen.
func TestReturnToFolderAndKeepAwake(t *testing.T) {
	d := Default()
	if !d.ReturnToFolder || !d.KeepAwake {
		t.Fatalf("defaults: return to folder %v, keep awake %v; want both on", d.ReturnToFolder, d.KeepAwake)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	for _, tc := range []struct {
		body          string
		folder, awake bool
	}{
		{`{}`, true, true},
		{`{"autoReconnect":true}`, true, true},
		{`{"returnToFolder":false}`, false, true},
		{`{"keepAwake":false}`, true, false},
		{`{"returnToFolder":false,"keepAwake":false}`, false, false},
	} {
		if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Load(path)
		if err != nil || got.ReturnToFolder != tc.folder || got.KeepAwake != tc.awake {
			t.Fatalf("%s: return to folder %v, keep awake %v, error %v", tc.body, got.ReturnToFolder, got.KeepAwake, err)
		}
	}
	s := Default()
	s.ReturnToFolder, s.KeepAwake = false, false
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || got.ReturnToFolder || got.KeepAwake {
		t.Fatalf("saved off: return to folder %v, keep awake %v, error %v", got.ReturnToFolder, got.KeepAwake, err)
	}
}
