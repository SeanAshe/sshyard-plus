package app

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"golang.org/x/crypto/ssh"
)

// A split inherits only its source pane, and only for the first shell.
// A reconnect with ReturnToFolder off still starts in the host's folder.
func TestSplitDirectorySSH(t *testing.T) {
	x := &returnExec{shell: "/bin/bash", home: "/home/demo"}
	srv := startMetricSrv(t, x.run)
	a, tt := newTestApp(t)
	s := a.Settings()
	s.ReturnToFolder = false
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	source := connected(t, a, tt, srv)
	h := source.host
	h.TerminalDir = "/host"
	if _, err := a.Store().Update(h); err != nil {
		t.Fatal(err)
	}
	source.s.Term.WriteString("\x1b]7;file:///srv/it%27s%20here\x07")
	a.SplitFocused(layout.Right)
	other := a.focused()
	const hostCD = "you said: cd '/host'"
	waitFor(t, tt, "the host folder", func() bool { return strings.Contains(other.s.Term.ScreenText(), hostCD) })
	other.s.Term.WriteString("\x1b]7;file:///other\x07")
	s.SplitCurrentDir = true
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	a.showPane(source)
	a.SplitFocused(layout.Bottom)
	child := a.focused()
	const splitCD = "you said: cd '/srv/it'\\''s here'"
	waitFor(t, tt, "quoted source folder", func() bool { return strings.Contains(child.s.Term.ScreenText(), splitCD) })
	child.s.Term.WriteString("\x1b]7;file:///changed\x07")
	waitFor(t, tt, "child folder", func() bool { return child.cwd == "/changed" })
	srv.Drop()
	waitFor(t, tt, "the host folder after reconnect", func() bool {
		return strings.Count(child.s.Term.ScreenText(), hostCD) == 2
	})
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.asked != 1 || strings.Count(child.s.Term.ScreenText(), splitCD) != 1 || strings.Contains(other.s.Term.ScreenText(), splitCD) {
		t.Fatalf("shell queried %d times, child %q, other %q", x.asked, child.s.Term.ScreenText(), other.s.Term.ScreenText())
	}
}

func TestSplitDirectoryProbe(t *testing.T) {
	x := &returnExec{shell: "/bin/bash", home: "/home/demo"}
	srv := startMetricSrv(t, func(ch ssh.Channel, cmd string) int {
		if strings.HasPrefix(cmd, "sh -c ") && strings.Contains(cmd, session.TagEnv) {
			io.WriteString(ch, "/srv/probed\n")
			return 0
		}
		return x.run(ch, cmd)
	})
	a, tt := newTestApp(t)
	s := a.Settings()
	s.ReturnToFolder, s.SplitCurrentDir = false, true
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	source := connected(t, a, tt, srv)
	waitFor(t, tt, "probed directory without a Files pane", func() bool {
		tt.Advance(probeEvery)
		return source.cwd == "/srv/probed" && source.probe == probeIdle
	})
	a.SplitFocused(layout.Right)
	child := a.focused()
	waitFor(t, tt, "probed directory in the split", func() bool {
		return strings.Contains(child.s.Term.ScreenText(), "you said: cd '/srv/probed'")
	})
	if _, err := source.s.Write([]byte("cd /another\r")); err != nil {
		t.Fatal(err)
	}
	if got := source.splitDir(source.host, source.s.Config().Key); got != "" {
		t.Errorf("stale probe after Enter: %q", got)
	}
}

func TestSplitDirectoryReports(t *testing.T) {
	a, tt := newTestApp(t)
	srv := startMetricSrv(t, (&returnExec{}).run)
	c := connected(t, a, tt, srv)
	dir := func() string { return c.splitDir(c.host, c.s.Config().Key) }
	report := func(url string) { c.s.Term.WriteString("\x1b]7;file://" + url + "\x07") }
	report("127.0.0.1/work")
	waitFor(t, tt, "same host", func() bool { return c.cwd == "/work" })
	if got := dir(); got != "/work" {
		t.Fatalf("address: %q", got)
	}
	report("other/work")
	waitFor(t, tt, "failed hostname query", func() bool { return c.nameAsk == nameFailed })
	for _, url := range []string{"other/work", "other/foreign", "/bad%0A/../x", "/bad%00", "/bad%FF", "/bad%1B"} {
		report(url)
		if got := dir(); got != "" {
			t.Errorf("unsafe %q accepted as %q", url, got)
		}
	}
	report("/work")
	srv.Drop()
	waitFor(t, tt, "reconnected", func() bool {
		st := c.s.Status()
		return st.State == session.Connected && st.Connects == 2
	})
	if got := dir(); got != "" {
		t.Fatalf("previous connection's report: %q", got)
	}
	report("/work")
	if got := dir(); got != "/work" {
		t.Fatalf("same folder reported on new connection: %q", got)
	}
}

func TestSplitDirectoryUnknownShell(t *testing.T) {
	x := &returnExec{shell: "/bin/tcsh", home: "/home/demo"}
	srv := startMetricSrv(t, func(ch ssh.Channel, cmd string) int {
		if cmd == "hostname" {
			io.WriteString(ch, "box.example.com\n")
			return 0
		}
		return x.run(ch, cmd)
	})
	a, tt := newTestApp(t)
	a.settings.SplitCurrentDir = true
	source := connected(t, a, tt, srv)
	h := source.host
	h.TerminalDir = "/host"
	if _, err := a.Store().Update(h); err != nil {
		t.Fatal(err)
	}
	source.s.Term.WriteString("\x1b]7;file://box/work\x07")
	waitFor(t, tt, "verified short hostname", func() bool {
		return source.splitDir(h, source.s.Config().Key) == "/work"
	})
	a.SplitFocused(layout.Right)
	child := a.focused()
	waitFor(t, tt, "the host folder", func() bool {
		return strings.Contains(child.s.Term.ScreenText(), "you said: cd '/host'")
	})
	if _, err := child.s.Write([]byte("pwd\r")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "command after startup", func() bool {
		return strings.Contains(child.s.Term.ScreenText(), "you said: pwd")
	})
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.asked != 1 || strings.Contains(child.s.Term.ScreenText(), "/work") {
		t.Fatalf("shell queried %d times, commands %q", x.asked, child.s.Term.ScreenText())
	}
}

func TestSplitDirectoryEligibility(t *testing.T) {
	a, tt := newTestApp(t)
	source := connected(t, a, tt, startMetricSrv(t, (&returnExec{}).run))
	source.s.Term.WriteString("\x1b]7;file:///work\x07")
	key := source.s.Config().Key
	for _, tc := range []struct {
		name string
		edit func(*conn, *assets.Host)
	}{
		{"Files", func(c *conn, _ *assets.Host) { c.kind = layout.Files }},
		{"Docker", func(c *conn, _ *assets.Host) { c.dockerTarget = &dockerTarget{} }},
		{"container", func(c *conn, _ *assets.Host) { c.container = true }},
		{"tmux", func(c *conn, _ *assets.Host) { c.start.mark = &tmuxMark{} }},
		{"host tmux", func(_ *conn, h *assets.Host) { h.Tmux = "main" }},
		{"one-shot pending", func(c *conn, _ *assets.Host) { c.start.once = "run" }},
		{"one-shot ran", func(c *conn, _ *assets.Host) { c.start.ran = true }},
		{"Telnet", func(_ *conn, h *assets.Host) { h.Protocol = assets.ProtoTelnet }},
		{"other host", func(_ *conn, h *assets.Host) { h.ID = "other" }},
	} {
		c := &conn{kind: layout.Terminal, s: source.s, host: source.host, start: &shellStart{}}
		dest := source.host
		tc.edit(c, &dest)
		if got := c.splitDir(dest, key); got != "" {
			t.Errorf("%s: inherited %q", tc.name, got)
		}
	}
	if got := source.splitDir(source.host, key+"changed"); got != "" {
		t.Errorf("changed connection: inherited %q", got)
	}
}

func TestSplitDirectoryLocal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh")
	}
	withShells(t, session.Shell{ID: "sh", Name: "sh", Path: "/bin/sh"})
	a, tt := newTestApp(t)
	a.settings.SplitCurrentDir = true
	id, err := a.OpenLocalShell("sh")
	c := shellPane(t, a, id, err)
	waitFor(t, tt, "local shell", func() bool { return c.s.Status().State == session.Connected })
	dir := t.TempDir()
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	c.s.Term.WriteString("\x1b]7;file://" + name + dir + "\x07")
	a.SplitFocused(layout.Bottom)
	if got := a.focused(); got == c || got.host.ID != c.host.ID || got.s.Dir() != dir {
		t.Fatalf("local split %q at %q, want %q at %q", got.host.ID, got.s.Dir(), c.host.ID, dir)
	}
	if localSplitDir(dir, name+"-other") != "" || localSplitDir(filepath.Join(dir, "missing"), "") != "" {
		t.Error("accepted a foreign or missing folder")
	}
}
