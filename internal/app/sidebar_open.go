package app

import (
	"reflect"
	"slices"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// The sidebar belongs to the main window. Only its unlocked frames start
// connections, even if confirmation or authorization finished elsewhere.
const (
	hostBatchSize  = 4
	hostBatchDelay = 250 * time.Millisecond
)

type hostBatch struct {
	initialTab int
	confirming bool
	requested  []assets.Host
	pending    []assets.Host
	next       time.Time
}

// groupHosts includes the whole subtree, independent of search and folding.
func (a *App) groupHosts(group string) []assets.Host {
	return slices.DeleteFunc(a.store.List(), func(h assets.Host) bool {
		return !assets.InGroupTree(h.Group, group)
	})
}

func (a *App) hostBatchBusy() bool {
	return a.opening.confirming || len(a.opening.pending) > 0 ||
		a.unlock.busy || a.unlock.modal || a.unlock.after != nil || a.masterPwOpen
}

// openHosts freezes the selection in display order. Count hosts only once,
// even if checked both individually and as part of a group.
func (a *App) openHosts(hosts []assets.Host) {
	if len(hosts) == 0 || a.hostBatchBusy() {
		return
	}
	seen := make(map[string]bool, len(hosts))
	targets := make([]assets.Host, 0, len(hosts))
	confirm := a.search != ""
	for _, h := range hosts {
		if !seen[h.ID] {
			seen[h.ID] = true
			targets = append(targets, h)
			confirm = confirm || h.PreConnect || h.Startup
		}
	}
	a.opening = hostBatch{initialTab: a.activeTabID()}
	if confirm || len(targets) > hostBatchSize {
		a.opening.confirming, a.opening.requested = true, targets
		return
	}
	a.queueHosts(targets)
}

func (a *App) hostBatchView(m locales.Messages) {
	show(func() bool { return a.opening.confirming }, func() {
		hosts := a.opening.requested
		confirm(&a.opening.confirming, m.OpenSelectedHosts, func() string {
			return m.OpenHostsConfirm(m.HostCount(len(hosts)))
		}, m.Cancel(), m.Connect(), func() { a.queueHosts(hosts) })
		ui.OnCleanup(func() {
			if !a.opening.confirming {
				a.opening.requested = nil
			}
		})
	})
}

// withSecrets holds just one continuation. Request it once, before opening
// any pane, so cancellation leaves neither a queue nor a waiting session.
func (a *App) queueHosts(hosts []assets.Host) {
	a.opening.confirming, a.opening.requested = false, nil
	queue := func() {
		a.opening.pending = hosts
		a.invalidateMain()
	}
	if !slices.ContainsFunc(hosts, func(h assets.Host) bool {
		return a.connectionNeedsSecrets(h) && a.batchHostCurrent(h)
	}) {
		queue()
		return
	}
	if a.hostBatchBusy() {
		a.toast(func(m locales.Messages) ui.Toast {
			return ui.Toast{Title: m.SecretsAuthorizing(), Type: "error"}
		})
		return
	}
	a.withSecrets(queue)
}

// advanceHostBatch starts one wave and returns the wait until the next.
// Later waves must not take the keyboard while the user is typing.
func (a *App) advanceHostBatch(now time.Time) time.Duration {
	b := &a.opening
	if len(b.pending) == 0 || a.winState != a.main || a.main.gone || a.quitting.Load() || !a.ready() || a.appLocked() {
		return 0
	}
	if now.Before(b.next) {
		return b.next.Sub(now)
	}
	active, focus, page := a.ws.Active, a.focusReq, a.page
	keep := !b.next.IsZero() || a.activeTabID() != b.initialTab || page != pageWorkspace
	n := min(len(b.pending), hostBatchSize)
	for _, h := range b.pending[:n] {
		a.openBatchHost(h)
	}
	if keep {
		a.page = page
		if active >= 0 {
			a.ws.Active, a.focusReq = active, focus
		}
	}
	b.pending = b.pending[n:]
	if len(b.pending) == 0 {
		a.opening = hostBatch{}
		return 0
	}
	b.next = now.Add(hostBatchDelay)
	return hostBatchDelay
}

// Recheck the saved target immediately before Connect. A host may have
// been edited, deleted or replaced during the dialog or between waves.
func (a *App) batchHostCurrent(target assets.Host) bool {
	h, ok := a.store.Get(target.ID)
	h.LastUsed = target.LastUsed
	return ok && reflect.DeepEqual(h, target)
}

func (a *App) openBatchHost(h assets.Host) {
	if !a.batchHostCurrent(h) {
		a.toast(func(m locales.Messages) ui.Toast {
			return ui.Toast{Title: m.OpenHostChanged(a.pv(h.Label())), Type: "error"}
		})
		return
	}
	// A one-run password may have been forgotten since the selection.
	if a.connectionNeedsSecrets(h) {
		a.toast(func(m locales.Messages) ui.Toast {
			return ui.Toast{Title: m.OpenFailed(a.pv(h.Label()), m.SecretsLockedTitle()), Type: "error"}
		})
		return
	}
	if _, err := a.Connect(h.ID, openAt{}); err != nil {
		a.toast(func(m locales.Messages) ui.Toast {
			return ui.Toast{Title: m.OpenFailed(a.pv(h.Label()), a.errText(m, h, err)), Type: "error"}
		})
	}
}
