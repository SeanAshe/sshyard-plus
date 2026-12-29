package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/locales"
	"golang.org/x/crypto/ssh"
)

// The test SSH server serves actual SFTP requests. Its exec channel can
// hold or refuse the Linux foreground probe independently of the listing.
func shellProbe(reply func() string) func(ssh.Channel, string) int {
	return func(ch ssh.Channel, cmd string) int {
		if !strings.HasPrefix(cmd, "sh -c ") || !strings.Contains(cmd, `readlink "$d/exe"`) {
			return 127
		}
		out := reply()
		if out == "" {
			return 1
		}
		if _, err := io.WriteString(ch, out+"\n"); err != nil {
			return 1
		}
		return 0
	}
}

func subfolder(t *testing.T, root, name string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestFollowFilesNavigation(t *testing.T) {
	skipWindowsSFTP(t)
	var probes atomic.Int32
	a, tt, fc, tc, sh := folderShellOn(t, shellProbe(func() string { probes.Add(1); return "/bin/bash" }))
	s := &fc.fs.remote
	home := s.dir
	first := subfolder(t, home, "it's $(here)")
	next := subfolder(t, home, "next")
	m := locales.In("en")
	if !a.following(fc) || a.followNavigation(fc, first) != nil {
		t.Fatal("host default can write to terminal")
	}
	a.followModes(fc, m)[2].Do()
	if fc.fs.twoWay == nil || fc.fs.twoWay.term != tc {
		t.Fatal("terminal not bound")
	}
	a.goTo(fc, true, first)
	var got string
	waitFor(t, tt, "automatic cd", func() bool { got += sh.take(); return strings.Contains(got, "\r") })
	if got != " "+session.CdCommand(first)+"\r" || a.focused() != fc || tc.s.UserEnters() != 0 {
		t.Fatalf("automatic input %q, user enters %d", got, tc.s.UserEnters())
	}
	// Neither a refresh nor an OSC report, even a delayed echo, sends a cd.
	a.listAgain(fc, true)
	tc.s.Term.WriteString("\x1b]7;file://" + first + "\x07")
	frame(tt)
	tc.s.Term.WriteString("\x1b]7;file://" + next + "\x07")
	waitFor(t, tt, "terminal directory", func() bool { return s.dir == next })
	if probes.Load() != 1 || sh.take() != "" {
		t.Fatal("terminal report echoed back")
	}
	// A cached directory deleted since its last visit is shown temporarily.
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	a.goTo(fc, true, first)
	waitFor(t, tt, "rejected listing", func() bool { return s.listErr && s.dir == next })
	if probes.Load() != 1 || tc.s.Enters() != 1 {
		t.Fatal("unsuccessful navigation sent a cd")
	}
	a.followModes(fc, m)[0].Do()
	if a.following(fc) || fc.fs.twoWay != nil {
		t.Fatal("off did not release the target")
	}
	a.followModes(fc, m)[1].Do()
	if !a.following(fc) || a.followNavigation(fc, home) != nil {
		t.Fatal("one-way mode can send")
	}
}

func TestFollowFilesLatest(t *testing.T) {
	skipWindowsSFTP(t)
	var calls atomic.Int32
	hold := make(chan struct{})
	a, tt, fc, tc, sh := folderShellOn(t, shellProbe(func() string {
		if calls.Add(1) == 1 {
			<-hold
		}
		return "/bin/zsh"
	}))
	defer func() {
		select {
		case <-hold:
		default:
			close(hold)
		}
	}()
	s := &fc.fs.remote
	first, second := subfolder(t, s.dir, "first"), subfolder(t, s.dir, "second")
	a.followModes(fc, locales.In("en"))[2].Do()
	a.goTo(fc, true, first)
	waitFor(t, tt, "first probe", func() bool { return calls.Load() == 1 })
	a.goTo(fc, true, second)
	waitFor(t, tt, "second listing", func() bool { return s.dir == second })
	close(hold)
	var got string
	waitFor(t, tt, "second cd", func() bool { got += sh.take(); return strings.Contains(got, "\r") })
	if calls.Load() != 2 || got != " "+session.CdCommand(second)+"\r" || tc.s.Enters() != 1 {
		t.Fatalf("superseded navigation sent input %q, probes %d", got, calls.Load())
	}
}

func TestFollowFilesRefusesInput(t *testing.T) {
	skipWindowsSFTP(t)
	var reply atomic.Value
	var calls atomic.Int32
	a, tt, fc, tc, sh := folderShellOn(t, shellProbe(func() string { calls.Add(1); return reply.Load().(string) }))
	s := &fc.fs.remote
	home := s.dir
	a.followModes(fc, locales.In("en"))[2].Do()
	for i, value := range []string{"busy", "", "/bin/busybox", "/bin/nu"} {
		reply.Store(value)
		dir := subfolder(t, home, []string{"busy", "failed", "busybox", "unknown"}[i])
		a.goTo(fc, true, dir)
		waitFor(t, tt, "probe", func() bool { return calls.Load() == int32(i+1) })
		// Barrier on the session's probe lock; no network sleeps.
		if _, err := tc.s.ProbeCwd(context.Background()); err == nil {
			t.Fatal("unexpected probe directory")
		}
		frame(tt)
		if tc.s.Enters() != 0 || !tc.s.LastInput().IsZero() || sh.take() != "" {
			t.Fatalf("sent or prefilled input for probe %q", value)
		}
	}
}

func TestFollowFilesPromptChanged(t *testing.T) {
	a, _, fc, tc, _ := folderShell(t)
	m := locales.In("en")
	a.followModes(fc, m)[2].Do()
	check := func(want bool) {
		t.Helper()
		if got := a.followNavigation(fc, "/srv") != nil; got != want {
			t.Fatalf("navigation eligible %v, want %v", got, want)
		}
	}
	check(true)
	tc.tv.suggest.typed = 1
	check(false)
	tc.tv.suggest.typed = 0
	a.bc.synced = map[int]bool{tc.id: true}
	check(false)
	a.bc.synced = nil
	tc.s.Term.WriteString("\x1b[?1049h")
	check(false)
	tc.s.Term.WriteString("\x1b[?1049l")
	check(true)
	tc.s.Term.WriteString("\x1b]7;file://other-host/srv\x07")
	check(false)
	tc.s.Term.WriteString("\x1b]7;file:///tmp\x07")
	check(true)
	tc.s.Term.WriteString("rm -r ")
	check(false)
}

func TestFollowingRequiresFilesState(t *testing.T) {
	a, _ := newTestApp(t)
	fc := &conn{kind: layout.Files}
	fc.host.CwdFollow = true
	if a.following(fc) {
		t.Fatal("pane without Files state follows a terminal")
	}
	fc.fs = &filesState{}
	if !a.following(fc) {
		t.Fatal("Files pane did not follow while waiting for SFTP")
	}
}

func TestFollowFilesBinding(t *testing.T) {
	a, tt, fc, tc, _ := folderShell(t)
	_, node := a.ws.Locate(tc.id)
	id, err := a.Connect(fc.host.ID, openAt{pane: node.ID, edge: layout.Right})
	if err != nil {
		t.Fatal(err)
	}
	other := a.conns[id]
	waitFor(t, tt, "second shell", func() bool { return other.s.Status().State == session.Connected })
	m := locales.In("en")
	a.followModes(fc, m)[2].Sub[0].Do()
	other.cwdSeq = 10
	if lead := a.leadTerminal(a.ws.ActiveTab().Items(), fc); lead != tc {
		t.Fatal("another terminal took over")
	}
	fs := fc.fs
	latest := time.Now()
	fs.echoes = []folderEcho{{"/first", time.Time{}, latest}, {"/second", time.Time{}, latest}}
	tc.cwd = "/first"
	if !fs.folderEcho(tc) || len(fs.echoes) != 1 {
		t.Fatal("late echo not recognized")
	}
	tc.cwd = "/third"
	if fs.folderEcho(tc) || len(fs.echoes) != 0 {
		t.Fatal("ignored independent terminal navigation")
	}
	tc.cwd = ""
	h, _ := a.host(fc.host.ID)
	h.CwdFollow = false
	if _, err := a.store.Update(h); err != nil {
		t.Fatal(err)
	}
	frame(tt)
	if fs.twoWay != nil || a.following(fc) {
		t.Fatal("host switch left two-way following on")
	}
}

func TestFollowFilesInFlight(t *testing.T) {
	skipWindowsSFTP(t)
	for _, action := range []string{"type", "toggle", "detach"} {
		t.Run(action, func(t *testing.T) {
			probing, release := make(chan struct{}), make(chan struct{})
			a, tt, fc, tc, sh := folderShellOn(t, shellProbe(func() string {
				close(probing)
				<-release
				return "/bin/bash"
			}))
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			dir := subfolder(t, fc.fs.remote.dir, "srv")
			m := locales.In("en")
			a.followModes(fc, m)[2].Do()
			a.goTo(fc, true, dir)
			waitFor(t, tt, "probe", func() bool {
				select {
				case <-probing:
					return true
				default:
					return false
				}
			})
			want := ""
			switch action {
			case "type":
				want = "x"
				if _, err := tc.s.Write([]byte(want)); err != nil {
					t.Fatal(err)
				}
			case "toggle":
				a.followModes(fc, m)[0].Do()
				a.followModes(fc, m)[2].Do()
			case "detach":
				if !a.ws.Detach(tc.id) {
					t.Fatal("detach failed")
				}
			}
			close(release)
			if _, err := tc.s.ProbeCwd(context.Background()); err == nil {
				t.Fatal("unexpected probe directory")
			}
			frame(tt)
			var got string
			waitFor(t, tt, "input", func() bool { got += sh.take(); return len(got) >= len(want) })
			if tc.s.Enters() != 0 || got != want {
				t.Fatalf("stale cd after %s, input %q", action, got)
			}
		})
	}
}
