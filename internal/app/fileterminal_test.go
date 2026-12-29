package app

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/sshtest"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func TestTerminalFolder(t *testing.T) {
	for _, dir := range []string{"", "relative", "~", "/../tmp", "/a\nb", "/a\rb", "/\xff", "/a\x1b", `/a\b`, "/" + strings.Repeat("x", 4096)} {
		if terminalFolder(dir) {
			t.Errorf("accepted %q", dir)
		}
	}
	if !terminalFolder("/") || !terminalFolder("/srv/it's $(here) ") {
		t.Error("refused an absolute directory")
	}
}

// folderShell connects a Files pane and a plain shell to a shared SSH server.
func folderShell(t *testing.T) (*App, *ui.Tester, *conn, *conn, *scriptShell) {
	t.Helper()
	return folderShellOn(t, nil)
}

func folderShellOn(t *testing.T, exec func(ssh.Channel, string) int) (*App, *ui.Tester, *conn, *conn, *scriptShell) {
	t.Helper()
	srv, shell := startScript(t, "")
	srv.Exec = exec
	srv.Shell = func(ch ssh.Channel, pty sshtest.PTY, resize <-chan sshtest.PTY) int {
		if _, err := io.WriteString(ch, "root@box:~# "); err != nil {
			return 1
		}
		return shell.run(ch, pty, resize)
	}
	var err error
	srv.SFTPRoot, err = filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, tt := newTestApp(t)
	h := addHost(t, a, srv, "box", "secret")
	h.CwdFollow = true
	if _, err := a.store.Update(h); err != nil {
		t.Fatal(err)
	}
	a.known.Add(srv.Addr, srv.HostKey.PublicKey())
	id, err := a.OpenFiles(h.ID, openAt{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fc := a.conns[id]
	waitFor(t, tt, "SFTP", func() bool { return fc.fs.remote.client != nil })
	tc := terminalBeside(t, a, tt, fc)
	waitFor(t, tt, "shell", func() bool { return strings.Contains(tc.s.Term.ScreenText(), "root@box") })
	a.showPane(fc)
	return a, tt, fc, tc, shell
}

func TestFileTerminalOpen(t *testing.T) {
	a, tt, fc, tc, sh := folderShell(t)
	m := locales.In("en")
	dir := "/srv/it's $(here)"
	a.cmdProbe = func(context.Context, *conn) (bool, error) { return true, nil }
	current := a.folderTerminalEntries(fc, dir, m)[0]
	if current.Disabled || current.Do == nil {
		t.Fatal("no single terminal target")
	}
	current.Do()
	var got string
	waitFor(t, tt, "current terminal cd", func() bool { got += sh.take(); return strings.Contains(got, "\r") })
	if a.focused() != tc || got != " "+session.CdCommand(dir)+"\r" {
		t.Fatalf("cd %q in wrong shell or wrong directory", got)
	}
	a.showPane(fc)
	folder := a.fileEntries(fc, true, m)
	folder[1].Do()
	fresh := a.focused()
	if fresh == tc || fresh.kind != layout.Terminal || fresh.s.Dir() != fc.fs.remote.dir {
		t.Fatalf("new shell did not start in %q", fc.fs.remote.dir)
	}
	got = ""
	waitFor(t, tt, "new terminal cd", func() bool { got += sh.take(); return strings.Contains(got, "\r") })
	if got != " "+session.CdCommand(fc.fs.remote.dir)+"\r" {
		t.Fatalf("new shell got %q", got)
	}
}

func TestFileTerminalTargets(t *testing.T) {
	a, tt, fc, tc, _ := folderShell(t)
	m := locales.In("en")
	_, node := a.ws.Locate(tc.id)
	id, err := a.Connect(fc.host.ID, openAt{pane: node.ID, edge: layout.Right})
	if err != nil {
		t.Fatal(err)
	}
	other := a.conns[id]
	waitFor(t, tt, "another terminal", func() bool { return other.s.Status().State == session.Connected })
	current := a.folderTerminalEntries(fc, "/srv", m)[0]
	if len(current.Sub) != 2 || current.Do != nil {
		t.Fatal("an ambiguous target can run without a choice")
	}
	selected := make(chan *conn, 1)
	a.cmdProbe = func(_ context.Context, c *conn) (bool, error) { selected <- c; return false, nil }
	current.Sub[1].Do()
	waitFor(t, tt, "chosen terminal", func() bool { return len(selected) > 0 })
	if got := <-selected; got != other {
		t.Fatalf("target %d, want %d", got.id, other.id)
	}
	other.container = true
	if targets := a.folderTerminals(fc); len(targets) != 1 || targets[0].term != tc {
		t.Fatal("container shell eligible")
	}
	other.container = false
	if !a.ws.Detach(other.id) {
		t.Fatal("could not detach terminal")
	}
	a.showPane(fc)
	current.Sub[1].Do()
	if a.focused() != fc || len(a.folderTerminals(fc)) != 1 {
		t.Fatal("selected a terminal on another tab")
	}
	tc.start.mu.Lock()
	tc.start.host = "work"
	tc.start.mu.Unlock()
	if len(a.folderTerminals(fc)) != 0 {
		t.Fatal("tmux shell eligible")
	}
	fc.dockerTarget = &dockerTarget{}
	if len(a.folderTerminalEntries(fc, "/srv", m)) != 0 {
		t.Fatal("container path sent to host")
	}
}
