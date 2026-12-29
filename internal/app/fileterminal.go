package app

import (
	"path"
	"slices"
	"strings"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/Licoy/sshyard/locales"
)

// A folder from a server must name exactly one absolute path. In particular,
// a backslash inside a quoted word is read differently by fish.
func terminalFolder(dir string) bool {
	p, ok := assets.CleanFavoritePath(dir)
	return ok && p == dir && path.IsAbs(dir) && !strings.Contains(dir, `\`)
}

// folderTerminal identifies both ends of a directory change. Neither moving
// a pane nor reconnecting it may redirect an outstanding action.
type folderTerminal struct {
	tab      *layout.Tab
	files    *sftpsvc.Client
	host     string
	term     *conn
	connects int
}

func (a *App) filesConnected(fc *conn) bool {
	if !hasPaths(fc) || fc.kind != layout.Files || fc.fs == nil || fc.s == nil || a.conns[fc.id] != fc {
		return false
	}
	st := fc.s.Status()
	return st.State == session.Connected && fc.fs.remote.client != nil && fc.fs.remote.connects == st.Connects
}

// folderTerminals are the ordinary SSH shells in the same tab, logged in
// through the same connection. A host's address or login may have changed
// since either pane opened.
func (a *App) folderTerminals(fc *conn) []folderTerminal {
	if !a.filesConnected(fc) {
		return nil
	}
	w := a.winOf(fc.id)
	if w == nil {
		return nil
	}
	t, _ := w.ws.Locate(fc.id)
	var out []folderTerminal
	for _, tc := range a.terminalPanes([]*layout.Tab{t}) {
		if !hasPaths(tc) || !sameServer(fc, tc) || !tc.keepsDir() || tc.s.Client() != fc.s.Client() {
			continue
		}
		if st := tc.s.Status(); st.State == session.Connected {
			out = append(out, folderTerminal{t, fc.fs.remote.client, fc.host.ID, tc, st.Connects})
		}
	}
	return out
}

func (a *App) canOpenFolder(fc *conn, target folderTerminal) bool {
	if a.appLocked() || a.page != pageWorkspace || a.ws.ActiveTab() != target.tab {
		return false
	}
	return slices.Contains(a.folderTerminals(fc), target)
}

// With several shells the user picks one explicitly by pane number.
func (a *App) terminalChoice(label string, targets []folderTerminal, choose func(folderTerminal)) menuEntry {
	entry := menuEntry{Icon: icons.Terminal, Label: label, Disabled: len(targets) == 0}
	if len(targets) == 1 {
		entry.Do = func() { choose(targets[0]) }
		return entry
	}
	for _, target := range targets {
		entry.Sub = append(entry.Sub, menuEntry{
			Icon: icons.Terminal, Label: a.paneName(target.term), Note: a.pv(target.term.cwd),
			Do: func() { choose(target) },
		})
	}
	return entry
}

func (a *App) folderTerminalEntries(fc *conn, dir string, m locales.Messages) []menuEntry {
	if !hasPaths(fc) || fc.kind != layout.Files {
		return nil
	}
	s := &fc.fs.remote
	host, client, seq := fc.host.ID, s.client, s.listSeq
	ready := func() bool {
		return terminalFolder(dir) && !a.appLocked() && a.filesConnected(fc) &&
			fc.host.ID == host && s.client == client && s.listSeq == seq
	}
	var targets []folderTerminal
	if ready() {
		targets = a.folderTerminals(fc)
	}
	current := a.terminalChoice(m.OpenInCurrentTerminal(), targets, func(target folderTerminal) {
		valid := func() bool { return ready() && a.canOpenFolder(fc, target) }
		if valid() {
			a.showPane(target.term)
			a.cdTerminal(target.term, dir, valid)
		}
	})
	canOpen := func() bool {
		h, ok := a.host(host)
		return ok && hasSSH(h) && ready() && fc.s.Config().Key == a.poolKey(h)
	}
	open := menuEntry{Icon: icons.Terminal, Label: m.PathFavoriteTerminal(), Disabled: !canOpen(), Do: func() {
		if canOpen() {
			if _, err := a.openPathTerminal(host, dir); err != nil {
				a.toastError(fieldError(m, err))
			}
		}
	}}
	return []menuEntry{current, open}
}
