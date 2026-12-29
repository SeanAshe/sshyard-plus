package app

import (
	"context"
	"net"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/sshtest"
)

func newBatchApp(t *testing.T) *App {
	t.Helper()
	a, _ := newLaunchTestApp(t, Platform{
		DataDir: t.TempDir(),
		Dial:    func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed },
	})
	return a
}

func checkBatchTabs(t *testing.T, a *App, want ...assets.Host) {
	t.Helper()
	if len(a.main.ws.Tabs) != len(want) || len(a.conns) != len(want) {
		t.Fatalf("got %d tabs and %d sessions for %d hosts", len(a.main.ws.Tabs), len(a.conns), len(want))
	}
	for i, tab := range a.main.ws.Tabs {
		c := a.conns[tab.Root.Item.ID]
		if !tab.Root.Leaf() || c == nil || c.host.ID != want[i].ID || c.waitingSecrets {
			t.Fatalf("expected one session on %s in tab %d", want[i].Name, i)
		}
	}
}

func TestOpenGroupHosts(t *testing.T) {
	a := newBatchApp(t)
	root := addGroupedHost(t, a, "db", "Prod")
	sub := addGroupedHost(t, a, "web", "Prod/Web/East")
	addGroupedHost(t, a, "other", "Production")
	addGroupedHost(t, a, "loose", "")
	a.search = "web"
	a.openHosts(a.groupHosts("Empty"))
	if a.hostBatchBusy() {
		t.Fatal("empty group started a batch")
	}
	a.openHosts(a.groupHosts("Prod"))
	if !a.opening.confirming || len(a.opening.requested) != 2 {
		t.Fatal("search hid a member or a similarly named group was included")
	}
	checkBatchTabs(t, a)
	a.search = ""
	addGroupedHost(t, a, "later", "Prod")
	a.queueHosts(a.opening.requested)
	a.advanceHostBatch(time.Now())
	checkBatchTabs(t, a, root, sub)
}

func TestOpenPickedHosts(t *testing.T) {
	a := newBatchApp(t)
	db := addGroupedHost(t, a, "db", "Prod")
	web := addGroupedHost(t, a, "web", "Prod/Web")
	other := addGroupedHost(t, a, "cache", "Prod/Web")
	a.OpenMultiSelect()
	a.pickGroup("Prod", true)
	a.pickHost(other.ID, false)
	a.pickHost(web.ID, true)
	hosts, _, _ := a.picked()
	bc := broadcastState{all: true, draft: "draft", noEnter: true}
	a.bc = bc
	a.openHosts(append(hosts, db, web, db))
	a.clearPicks()
	a.pickHost(other.ID, true)
	a.advanceHostBatch(time.Now())
	checkBatchTabs(t, a, db, web)
	if a.hostBatchBusy() || !reflect.DeepEqual(a.bc, bc) || a.unlocked() {
		t.Fatal("batch remained active, changed broadcast settings or requested secrets")
	}
}

func TestOpenHostsInWaves(t *testing.T) {
	a := newBatchApp(t)
	for i := range hostBatchSize + 3 {
		addGroupedHost(t, a, "host"+strconv.Itoa(i), "Prod")
	}
	hosts := a.store.List()
	a.openHosts(hosts)
	now := time.Now()
	if !a.opening.confirming || a.advanceHostBatch(now) != 0 || len(a.conns) > 0 {
		t.Fatal("large selection opened before confirmation")
	}
	a.queueHosts(a.opening.requested)
	a.lock.locked = true
	a.advanceHostBatch(now)
	a.lock.locked = false
	a.in(a.NewWindow(), func() { a.advanceHostBatch(now) })
	checkBatchTabs(t, a)
	delay := a.advanceHostBatch(now)
	if delay <= 0 || a.advanceHostBatch(now.Add(delay/2)) != delay/2 {
		t.Fatal("missing delay between waves")
	}
	checkBatchTabs(t, a, hosts[:hostBatchSize]...)
	a.ws.Active = 0
	changed := hosts[hostBatchSize]
	changed.Address = "another"
	if _, err := a.store.Update(changed); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Delete(hosts[hostBatchSize+1].ID); err != nil {
		t.Fatal(err)
	}
	a.advanceHostBatch(now.Add(delay))
	checkBatchTabs(t, a, slices.Delete(slices.Clone(hosts), hostBatchSize, hostBatchSize+2)...)
	if len(a.toasts) != 2 || a.ws.Active != 0 || a.hostBatchBusy() {
		t.Fatal("changed targets were not reported, focus moved or the batch stalled")
	}
}

func TestOpenHostsSerialAndDesktop(t *testing.T) {
	a := newBatchApp(t)
	port, err := a.store.Add(assets.Host{Protocol: assets.ProtoSerial, Serial: &assets.SerialLine{Device: "/dev/sshyard-test-missing"}})
	if err != nil {
		t.Fatal(err)
	}
	win, err := a.store.Add(assets.Host{Protocol: assets.ProtoRDP, Address: "192.0.2.10", User: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := a.Connect(port.ID, openAt{})
	if err != nil {
		t.Fatal(err)
	}
	a.openHosts([]assets.Host{port, win})
	a.advanceHostBatch(time.Now())
	checkBatchTabs(t, a, port, win)
	c := a.focused()
	if a.conns[id] == nil || c.kind != layout.Desktop || c.rd == nil || !c.rd.started {
		t.Fatal("serial pane was replaced or RDP did not use its desktop")
	}
}

func TestOpenHostsConfiguredCommandsAskFirst(t *testing.T) {
	for _, h := range []assets.Host{{Startup: true}, {PreConnect: true}} {
		a := newBatchApp(t)
		h.Address, h.User = "web", "demo"
		host, err := a.store.Add(h)
		if err != nil {
			t.Fatal(err)
		}
		a.openHosts([]assets.Host{host})
		if !a.opening.confirming {
			t.Fatal("configured commands did not ask for confirmation")
		}
		a.opening.confirming = false
		a.advanceHostBatch(time.Now())
		checkBatchTabs(t, a)
	}
}

func lockedBatchApp(t *testing.T, b *authorizationBackend) (*App, *dispatchPump) {
	t.Helper()
	dir := t.TempDir()
	kc, err := keychain.Open(keychain.OpenOptions{Path: filepath.Join(dir, "secrets.enc"), LockPath: filepath.Join(dir, "secrets.lock"), Scope: "sshyard", System: b.Memory})
	if err != nil {
		t.Fatal(err)
	}
	if err := kc.Set("saved", []byte("existing credential")); err != nil {
		t.Fatal(err)
	}
	if err := kc.Close(); err != nil {
		t.Fatal(err)
	}
	return newLaunchTestApp(t, Platform{DataDir: dir, Secrets: b, Dial: func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }})
}

func TestOpenHostsUnlockOnce(t *testing.T) {
	b := &authorizationBackend{Memory: keychain.NewMemory()}
	a, pump := lockedBatchApp(t, b)
	var hosts []assets.Host
	for _, name := range []string{"db", "web"} {
		h, err := a.store.Add(assets.Host{Name: name, Address: name, User: "demo", Auth: assets.AuthPassword})
		if err != nil {
			t.Fatal(err)
		}
		hosts = append(hosts, h)
	}
	other := addGroupedHost(t, a, "other", "")
	a.openHosts([]assets.Host{other})
	a.advanceHostBatch(time.Now())
	if a.unlock.busy || b.calls.Load() != 0 {
		t.Fatal("a host needing no saved secrets requested authorization")
	}
	b.fail.Store(true)
	a.openHosts(hosts)
	a.openHosts([]assets.Host{other})
	pumpUntil(t, pump, "authorization denied", func() bool { return a.unlock.modal })
	a.advanceHostBatch(time.Now())
	checkBatchTabs(t, a, other)
	if len(a.opening.pending) != 0 || b.calls.Load() != 1 {
		t.Fatal("denied authorization left work queued or prompted repeatedly")
	}
	b.fail.Store(false)
	a.retryUnlock()
	pumpUntil(t, pump, "authorization granted", a.unlocked)
	a.advanceHostBatch(time.Now())
	checkBatchTabs(t, a, other, hosts[0], hosts[1])
	if a.hostBatchBusy() || b.calls.Load() != 2 {
		t.Fatal("retry did not unlock the entire selection once")
	}
}

func TestOpenHostsCancelUnlock(t *testing.T) {
	b := &authorizationBackend{Memory: keychain.NewMemory()}
	b.fail.Store(true)
	a, pump := lockedBatchApp(t, b)
	saved, err := a.store.Add(assets.Host{Address: "saved", User: "demo", Auth: assets.AuthPassword})
	if err != nil {
		t.Fatal(err)
	}
	plain := addGroupedHost(t, a, "plain", "")
	a.openHosts([]assets.Host{plain, saved})
	pumpUntil(t, pump, "authorization denied", func() bool { return a.unlock.modal })
	checkBatchTabs(t, a)

	// Cancel in unlockModal drops the continuation. A later independent
	// unlock must not revive either member of the mixed batch.
	a.unlock.modal, a.unlock.after = false, nil
	b.fail.Store(false)
	a.withSecrets(nil)
	pumpUntil(t, pump, "unrelated unlock", a.unlocked)
	a.advanceHostBatch(time.Now())
	checkBatchTabs(t, a)
	if a.hostBatchBusy() {
		t.Fatal("canceling authorization blocked another batch")
	}
}

func TestOpenHostsIndependentTrust(t *testing.T) {
	a, pump := newLaunchTestApp(t, Platform{DataDir: t.TempDir()})
	a.withSecrets(nil)
	pumpUntil(t, pump, "unlock", a.unlocked)
	var hosts []assets.Host
	for _, name := range []string{"unknown", "known"} {
		srv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(srv.Close)
		if name == "known" {
			if err := a.known.Add(srv.Addr, srv.HostKey.PublicKey()); err != nil {
				t.Fatal(err)
			}
		}
		hosts = append(hosts, addHost(t, a, srv, name, "secret"))
	}
	a.openHosts(hosts)
	a.advanceHostBatch(time.Now())
	checkBatchTabs(t, a, hosts...)
	first, second := a.conns[a.ws.Tabs[0].Root.Item.ID], a.conns[a.ws.Tabs[1].Root.Item.ID]
	pumpUntil(t, pump, "separate host key checks", func() bool {
		a.checkFailures(en)
		return a.hostKey != nil && second.s.Status().State == session.Connected
	})
	if a.hostKey.conn != first.id || first.s.Status().State != session.Failed {
		t.Fatal("an unknown host was silently trusted or another connection was held up")
	}
}
