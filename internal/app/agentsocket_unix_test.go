//go:build darwin || linux

package app

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/locales"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// The Unix socket name must fit even on macOS, where t.TempDir may
// already exceed the socket path limit.
func serveLocalAgent(t *testing.T, a *App) ssh.PublicKey {
	t.Helper()
	home, err := os.MkdirTemp("", "sy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	a.p.HomeDir, a.p.LocalUser = home, "demo"
	priv, pub := newKey(t)
	keys := agent.NewKeyring()
	if err := keys.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(home, "my agent"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			agent.ServeAgent(keys, c)
			c.Close()
		}
	}()
	return pub
}

func setAgentSocket(t *testing.T, a *App, path string) {
	t.Helper()
	s := a.Settings()
	s.AgentSocket = path
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
}

func TestAgentSocketPoolAndReconnect(t *testing.T) {
	srv := startServer(t)
	a, tt := newTestApp(t)
	srv.AuthorizedKey = serveLocalAgent(t, a)
	h := addSrvHost(t, a, srv, "agent", assets.AuthAgent, "")
	setAgentSocket(t, a, "~/my agent")
	a.Connect(h.ID, openAt{})
	first := a.focused()
	waitConnected(t, a, tt, first.id)
	initial := first.s.Config()
	if initial.AgentSocket != filepath.Join(a.homeDir(), "my agent") || strings.Contains(initial.Key, "my agent") {
		t.Fatal("socket was not resolved privately")
	}

	setAgentSocket(t, a, "~/missing")
	a.Connect(h.ID, openAt{})
	next := a.focused()
	waitFor(t, tt, "bad socket", func() bool { return next.s.Status().State == session.Failed })
	if err := next.s.Status().Err; !errors.Is(err, session.ErrAgentSocketUnavailable) || strings.Contains(err.Error(), "missing") {
		t.Fatalf("bad socket: %v", err)
	}
	if first.s.Status().State != session.Connected || srv.Logins() != 1 {
		t.Fatal("changing the socket disrupted a live connection")
	}

	setAgentSocket(t, a, "~/my agent")
	next.s.Reconnect()
	waitFor(t, tt, "reconnected using new socket", func() bool {
		select {
		case <-next.s.Done():
			t.Fatalf("reconnect failed: %v", next.s.Status().Err)
		default:
		}
		return next.s.Status().State == session.Connected
	})
	if next.s.Config().Key != a.poolKey(h) || next.s.Config().Key == initial.Key || first.s.Client() == next.s.Client() {
		t.Fatal("reconnect reused stale socket settings or a stale pool entry")
	}
	if srv.Logins() != 2 {
		t.Fatalf("got %d logins, want two", srv.Logins())
	}
	setAgentSocket(t, a, "")
	cfg := a.hostConfig(h, nil, nil)
	if cfg.AgentSocket != "" || cfg.Key == next.s.Config().Key {
		t.Fatal("clearing the path did not restore the default")
	}
}

func TestAgentSocketMCPAndJumps(t *testing.T) {
	jump, target := startServer(t), startServer(t)
	jump.DirectTCPIP = true
	a, _ := newTestApp(t)
	jump.AuthorizedKey = serveLocalAgent(t, a)
	j := addSrvHost(t, a, jump, "jump", assets.AuthAsk, "")
	h := addSrvHost(t, a, target, "target", assets.AuthCredential, addCred(t, a, "password", "secret").ID)
	h.JumpChain = []string{j.ID}
	h, err := a.store.Update(h)
	if err != nil {
		t.Fatal(err)
	}
	before := a.poolKey(h)
	setAgentSocket(t, a, filepath.Join(a.homeDir(), "my agent"))
	if before == a.poolKey(h) {
		t.Fatal("a jump host using Auto did not change pool key")
	}
	raw := []byte(`{"host_id":"` + h.ID + `"}`)
	if _, err := a.mcpConnect(t.Context(), raw); !errors.Is(err, errMCPNeedsInput) {
		t.Fatalf("MCP used an Auto jump without permission: %v", err)
	}
	s := a.Settings()
	s.LocalKeysMCP = true
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if _, err := a.mcpConnect(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	s.LocalKeys = false
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if _, err := a.mcpConnect(t.Context(), raw); !errors.Is(err, errMCPNeedsInput) {
		t.Fatalf("MCP bypassed the local key switch: %v", err)
	}
	j.Auth = assets.AuthAgent
	if _, err := a.store.Update(j); err != nil {
		t.Fatal(err)
	}
	if _, err := a.mcpConnect(t.Context(), raw); err != nil {
		t.Fatalf("explicit agent jump: %v", err)
	}
}

func TestAgentSocketDeviceOnly(t *testing.T) {
	a, _ := newTestApp(t)
	const local = "~/local agent"
	setAgentSocket(t, a, local)
	p, err := a.collectBackup(false)
	if err != nil || p.Settings.AgentSocket != "" {
		t.Fatalf("socket included in backup data: %v", err)
	}
	p.Settings.AgentSocket = local
	raw, err := a.packBackup(p)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := unpackBackup(raw)
	if err != nil || restored.Settings.AgentSocket != "" {
		t.Fatalf("socket included in archive: %v", err)
	}
	restored.Settings.AgentSocket = "~/foreign"
	if err := a.restoreBackup(en, restored); err != nil {
		t.Fatal(err)
	}
	saved, err := settings.Load(filepath.Join(a.p.DataDir, "settings.json"))
	if err != nil || saved.AgentSocket != local || a.Settings().AgentSocket != local {
		t.Fatalf("restore changed the local socket: %v", err)
	}
}

func TestAgentSocketDraft(t *testing.T) {
	a, _ := newTestApp(t)
	setAgentSocket(t, a, "~/original")
	a.socketEditor = agentSocketEditor{input: "relative", dirty: true, focused: true}
	a.commitAgentSocket()
	a.syncChoices()
	if a.socketEditor.input != "relative" || !a.socketEditor.dirty || a.Settings().AgentSocket != "~/original" {
		t.Fatal("invalid draft was lost or became the active socket")
	}
	a.socketEditor.input = "~/new socket"
	a.socketEditor.focused = true
	a.syncChoices()
	if a.Settings().AgentSocket != "~/original" {
		t.Fatal("a partial edit changed the active socket")
	}
	a.commitAgentSocket()
	if a.Settings().AgentSocket != "~/new socket" || a.socketEditor.dirty {
		t.Fatal("valid draft was not committed on leaving the page")
	}
	a.socketEditor = agentSocketEditor{dirty: true, focused: true}
	a.commitAgentSocket()
	if a.Settings().AgentSocket != "" {
		t.Fatal("clearing the draft failed to restore the default")
	}
}

// presetPath is the path of the built-in preset id on this platform.
func presetPath(t *testing.T, id string) string {
	t.Helper()
	for _, p := range session.AgentSocketPresets() {
		if p.ID == id {
			return p.Path
		}
	}
	t.Fatalf("no %s preset on this platform", id)
	return ""
}

// TestAgentSocketPresetNames: every built-in preset has a name of its own
// in every supported language, not its internal ID.
func TestAgentSocketPresetNames(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "ko", "ja"} {
		m := locales.In(lang)
		if m.LocalKeysAgentSocketSystem() == "" || m.LocalKeysAgentSocketCustom() == "" {
			t.Fatalf("%s: a select choice has no label", lang)
		}
		for _, p := range session.AgentSocketPresets() {
			if name := agentSocketName(m, p.ID); name == "" || name == p.ID {
				t.Fatalf("%s: preset %s has no name: %q", lang, p.ID, name)
			}
		}
	}
}

func TestAgentSocketPresetChoice(t *testing.T) {
	a, _ := newTestApp(t)
	preset := presetPath(t, session.AgentSocket1Password)
	s, changed := a.Settings(), 0
	tick := func() { changed++ }
	a.socketEditor.preset = session.AgentSocket1Password
	a.chooseAgentSocket(&s, tick)
	if changed != 1 || s.AgentSocket != preset || a.socketEditor.input != preset {
		t.Fatalf("preset not saved at once: %q, %d", s.AgentSocket, changed)
	}
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if got := a.Settings().AgentSocket; got != preset || a.socketEditor.preset != session.AgentSocket1Password {
		t.Fatalf("applied %q, preset %q", got, a.socketEditor.preset)
	}
	s = a.Settings()
	a.socketEditor.preset = agentSocketSystem
	a.chooseAgentSocket(&s, tick)
	if changed != 2 || s.AgentSocket != "" {
		t.Fatalf("system default not applied at once: %q, %d", s.AgentSocket, changed)
	}
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	s = a.Settings()
	a.socketEditor.preset = agentSocketCustom
	a.chooseAgentSocket(&s, tick)
	if changed != 2 || s.AgentSocket != "" || a.socketEditor.preset != agentSocketCustom {
		t.Fatalf("custom changed the setting: %q, %d", s.AgentSocket, changed)
	}
}

func TestAgentSocketPresetSaveFailure(t *testing.T) {
	a, _ := newTestApp(t)
	dir := a.p.DataDir
	file := filepath.Join(dir, "settings.json")
	for _, tc := range []struct{ current, choose string }{
		{"", session.AgentSocket1Password},
		{presetPath(t, session.AgentSocket1Password), agentSocketSystem},
		{"/custom.sock", session.AgentSocketBitwarden},
	} {
		setAgentSocket(t, a, tc.current)
		before := a.socketEditor
		key, path := a.agentConnection("host")
		s := a.Settings()
		changed := false
		a.socketEditor.preset = tc.choose
		a.chooseAgentSocket(&s, func() { changed = true })
		if !changed || s.AgentSocket == tc.current {
			t.Fatalf("choice %q did not change the draft", tc.choose)
		}
		// Using a file as the data directory forces the write to fail.
		a.p.DataDir = file
		err := a.ApplySettings(s)
		a.p.DataDir = dir
		if err == nil || a.Settings().AgentSocket != tc.current || a.socketEditor != before {
			t.Fatalf("failed choice %q: %v, setting %q, editor %+v, want %+v", tc.choose, err, a.Settings().AgentSocket, a.socketEditor, before)
		}
		if k, p := a.agentConnection("host"); k != key || p != path {
			t.Fatal("failed choice changed the connection key or socket")
		}
	}
}

func TestAgentSocketCustomSaveFailure(t *testing.T) {
	a, _ := newTestApp(t)
	setAgentSocket(t, a, "/original.sock")
	dir := a.p.DataDir
	a.p.DataDir = filepath.Join(dir, "settings.json")
	defer func() { a.p.DataDir = dir }()
	// A failed save keeps a pending custom edit, including an invalid
	// one when a different preference is what triggered the save.
	for _, path := range []string{"relative", presetPath(t, session.AgentSocket1Password)} {
		before := agentSocketEditor{preset: agentSocketCustom, input: path, dirty: true}
		a.socketEditor = before
		s := a.Settings()
		s.LocalKeys = !s.LocalKeys
		a.saveAgentSocket(&s)
		if err := a.ApplySettings(s); err == nil || a.socketEditor != before || a.Settings().AgentSocket != "/original.sock" {
			t.Fatalf("failed save with custom draft %q: %v, editor %+v", path, err, a.socketEditor)
		}
	}
}

func TestAgentSocketPresetInvalidHome(t *testing.T) {
	a, _ := newTestApp(t)
	a.p.HomeDir = "relative"
	setAgentSocket(t, a, "/original.sock")
	s, before := a.Settings(), a.socketEditor
	a.socketEditor.preset = session.AgentSocket1Password
	a.chooseAgentSocket(&s, func() { t.Fatal("unexpanded preset submitted") })
	if a.socketEditor != before || s.AgentSocket != before.input {
		t.Fatalf("unexpanded preset left draft %q, editor %+v", s.AgentSocket, a.socketEditor)
	}
	if a.agentSocketPresetOf(presetPath(t, session.AgentSocket1Password)) != agentSocketCustom {
		t.Fatal("unexpanded saved path matched a preset")
	}
}

func TestAgentSocketPresetSync(t *testing.T) {
	a, _ := newTestApp(t)
	one := presetPath(t, session.AgentSocket1Password)
	if a.agentSocketPresetOf("") != agentSocketSystem || a.agentSocketPresetOf(one) != session.AgentSocket1Password ||
		a.agentSocketPresetOf("~/.elsewhere/agent.sock") != agentSocketCustom {
		t.Fatal("preset lookup does not match the stored paths")
	}
	expanded := filepath.Join(a.homeDir(), strings.TrimPrefix(one, "~/"))
	// An outside change, as a restore makes, shows the preset its path
	// names, even when that path is the expanded form, and stores it as
	// given.
	setAgentSocket(t, a, expanded)
	if got := a.socketEditor.preset; got != session.AgentSocket1Password {
		t.Fatalf("expanded preset path shows %q", got)
	}
	if a.Settings().AgentSocket != expanded || a.socketEditor.input != expanded {
		t.Fatal("an outside path was rewritten")
	}
	// A path typed as custom stays custom in this session, also when it
	// names a built-in socket.
	s := a.Settings()
	a.socketEditor.preset = agentSocketCustom
	a.socketEditor.input = "~/my custom.sock"
	a.socketEditor.dirty = true
	if !a.saveAgentSocket(&s) {
		t.Fatal("custom path was not saved")
	}
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	a.socketEditor.input = expanded
	a.socketEditor.dirty = true
	s = a.Settings()
	if !a.saveAgentSocket(&s) {
		t.Fatal("custom path equal to a preset was not saved")
	}
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if a.socketEditor.preset != agentSocketCustom {
		t.Fatalf("custom jumped to %q", a.socketEditor.preset)
	}
	if a.Settings().AgentSocket != expanded {
		t.Fatal("the custom path was rewritten")
	}
	// A fresh session reads the path and shows its preset.
	a.socketEditor = agentSocketEditor{}
	a.syncChoices()
	if a.socketEditor.preset != session.AgentSocket1Password {
		t.Fatalf("restart shows %q", a.socketEditor.preset)
	}
}

func TestAgentSocketConcurrentSnapshots(t *testing.T) {
	a := &App{}
	initial, path := a.agentConnection("host")
	if path != "" {
		t.Fatal("zero value changed the default socket")
	}
	start := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-start
		for range 500 {
			a.settings.AgentSocket = "/private/a"
			a.syncAgentSocket()
			a.settings.AgentSocket = "/private/b"
			a.syncAgentSocket()
		}
	}()
	close(start)
	seen := map[string]string{initial: ""}
	for {
		key, path := a.agentConnection("host")
		if prev, found := seen[key]; found && path != prev {
			t.Fatal("the same connection key was paired with different sockets")
		}
		seen[key] = path
		select {
		case <-done:
			return
		default:
		}
	}
}
