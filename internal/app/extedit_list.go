package app

import (
	"strconv"

	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Both the list and the toolbar use only the watcher's in-memory state.
// A skipped save advances the watcher's baseline, but not the server version.
func (ed *extEdit) skippedUpload() bool {
	return ed.state == extWatching && ed.observed.sum == ed.baseline.sum && ed.baseline.sum != ed.ver.Sum
}

func (ed *extEdit) synced() bool {
	return ed.state == extWatching && !ed.launching && ed.observed.info != nil &&
		ed.observed.sum == ed.baseline.sum && ed.baseline.sum == ed.ver.Sum
}

type extGroups struct {
	active, synced []*extEdit
}

func (fs *filesState) groupExternalEdits() extGroups {
	var g extGroups
	for _, ed := range fs.edits {
		if ed.synced() {
			g.synced = append(g.synced, ed)
		} else {
			g.active = append(g.active, ed)
		}
	}
	return g
}

func (fs *filesState) externalAttention() (count int, urgent bool) {
	for _, ed := range fs.edits {
		if ed.needsAnswer() || ed.state == extFailed {
			count++
			urgent = urgent || ed.state == extConflict || ed.state == extFailed
		}
	}
	return count, urgent
}

func (a *App) extEditsAction(cn *conn, m locales.Messages) barAction {
	fs := cn.fs
	n, urgent := fs.externalAttention()
	b := IconButton{Icon: icons.ExternalEdit, Label: m.ExternalEdits(), Active: fs.extView.open, Size: Tiny, BadgeDanger: urgent}
	if n > 0 {
		b.Badge = strconv.Itoa(n)
	}
	return barAction{Key: "extedits", Button: b, Do: func() {
		fs.extView.open, fs.extView.showSynced = true, false
	}}
}

func (a *App) extEditList(cn *conn, tok theme.Tokens, m locales.Messages) {
	fs := cn.fs
	v := &fs.extView
	groups := computed(fs.groupExternalEdits)
	row := func(i int, ed *extEdit) { a.extEditRow(cn, tok, m, i, ed) }
	ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space(0.5))).Children(func() {
		rows(func() []*extEdit { return groups().active }, row)
		show(func() bool { return len(groups().synced) > 0 }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space(1)), s.Padding(theme.Space(1))).Children(func() {
				liveIconButton(func() IconButton {
					icon, label := icons.Collapse, m.ExtShowSynced()
					if v.showSynced {
						icon, label = icons.Expand, m.ExtHideSynced()
					}
					return IconButton{Icon: icon, Label: label, Size: Small, Toggle: true, Active: v.showSynced}
				}, func() { v.showSynced = !v.showSynced })
				ui.Text(val(func() string { return m.ExtSyncedCount(strconv.Itoa(len(groups().synced))) })).Style(s.FontSize(theme.Footnote), s.FontWeight(600))
				ui.Spacer()
				show(func() bool { return v.stopping }, func() { ui.Spinner() })
				pill(m.ExtStopSynced(), false, true, func() bool { return v.stopping }, fs.askStopSynced)
			})
			show(func() bool { return v.showSynced }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space(0.5))).Children(func() {
					rows(func() []*extEdit { return groups().synced }, row)
				})
			})
		})
	})
}

func (a *App) extBatchView(cn *conn, m locales.Messages) {
	anew(func() *extStopBatch { return cn.fs.extView.batch }, func(batch *extStopBatch) {
		if batch == nil {
			return
		}
		title := m.ExtStopSyncedTitle(strconv.Itoa(len(batch.copies)))
		ask(&batch.open, func() string { return title }, m.ExtStopSyncedMessage,
			ui.AlertButton{Label: m.Cancel()},
			ui.AlertButton{Label: m.ExtStopConfirm(), Destructive: true, OnClick: func() { a.stopSynced(cn, batch) }})
		when(func() bool { return !batch.open }, func() { batch.fs.extView.batch = nil })
	})
}
