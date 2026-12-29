package app

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// dockerPull pulls the image ref, which can take a while, then reads the lists again.
func (a *App) dockerPull(tc *conn, ref string) {
	d := a.docker
	client := tc.s.Client()
	if client == nil || d.busy != "" || ref == "" {
		return
	}
	d.busy = ref
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), pullTimeout)
		err := session.DockerDo(ctx, client, session.DockerPull, ref)
		cancel()
		a.post(func() {
			if d.gen != gen {
				return
			}
			d.busy, d.at = "", time.Time{}
			if err != nil {
				a.toasts = append(a.toasts, func(m locales.Messages) ui.Toast {
					return ui.Toast{Title: dockerErrText(m, err), Type: "error"}
				})
				return
			}
			name := ref
			a.toasts = append(a.toasts, func(m locales.Messages) ui.Toast {
				return ui.Toast{Title: m.DockerPulled(name), Type: "success"}
			})
		})
	}()
}

// dockerPrune removes dangling images, or unused networks or volumes.
func (a *App) dockerPrune(tc *conn, p session.DockerPrune) {
	d := a.docker
	client := tc.s.Client()
	if client == nil || d.busy != "" {
		return
	}
	d.busy = "prune"
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), composeTimeout)
		out, err := session.PruneDocker(ctx, client, p)
		cancel()
		a.post(func() {
			if d.gen != gen {
				return
			}
			d.busy, d.at = "", time.Time{}
			if err != nil {
				a.toasts = append(a.toasts, func(m locales.Messages) ui.Toast {
					return ui.Toast{Title: dockerErrText(m, err), Type: "error"}
				})
				return
			}
			space := session.ReclaimedSpace(out)
			a.toasts = append(a.toasts, func(m locales.Messages) ui.Toast {
				title := m.DockerPruned()
				if space != "" {
					title = m.DockerPrunedSpace(space)
				}
				return ui.Toast{Title: title, Type: "success"}
			})
		})
	}()
}

// dockerInspect reads docker inspect of ref into the inspect sheet.
func (a *App) dockerInspect(tc *conn, kind session.InspectKind, ref, name string) {
	d := a.docker
	client := tc.s.Client()
	if client == nil || !session.DockerRefOK(ref) {
		return
	}
	d.logsOpen = false
	d.inspectOpen, d.inspectKind, d.inspectRef, d.inspectName = true, kind, ref, name
	d.inspectBusy, d.inspectErr, d.inspectText = true, "", ""
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
		out, err := session.InspectDocker(ctx, client, kind, ref)
		cancel()
		a.post(func() {
			if d.gen != gen || d.inspectRef != ref || d.inspectKind != kind {
				return
			}
			d.inspectBusy, d.inspectText = false, prettyJSON(out)
			if err != nil {
				d.inspectErr = err.Error()
			}
		})
	}()
}

func prettyJSON(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return s
	}
	return string(b)
}

// dockerCompose runs action on the project comp, then reads the lists again.
// Compose Down is asked about first; this runs it once that is confirmed.
func (a *App) dockerCompose(tc *conn, action session.ComposeAction, comp session.Compose) {
	d := a.docker
	client := tc.s.Client()
	if client == nil || d.busy != "" || !session.ComposeOK(comp) {
		return
	}
	d.busy = "compose:" + comp.Name
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), composeTimeout)
		err := session.ComposeDo(ctx, client, action, comp)
		cancel()
		a.post(func() {
			if d.gen != gen {
				return
			}
			d.busy, d.at, d.detailAt = "", time.Time{}, time.Time{}
			if err != nil {
				a.toasts = append(a.toasts, func(m locales.Messages) ui.Toast {
					return ui.Toast{Title: dockerErrText(m, err), Type: "error"}
				})
			}
		})
	}()
}

// composeLogs reads the project's logs into the logs sheet.
func (a *App) composeLogs(tc *conn, comp session.Compose) {
	d := a.docker
	client := tc.s.Client()
	if client == nil || !session.ComposeOK(comp) {
		return
	}
	ref := "compose:" + comp.Name
	d.inspectOpen = false
	d.logsOpen, d.logsRef, d.logsName, d.logsComp = true, ref, comp.Name, comp
	d.logsBusy, d.logsErr = true, ""
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), composeTimeout)
		out, err := session.ComposeLogs(ctx, client, comp, dockerLogLines)
		cancel()
		a.post(func() {
			if d.gen != gen || d.logsRef != ref {
				return
			}
			d.logsBusy, d.logs = false, out
			if err != nil {
				d.logsErr = err.Error()
			}
		})
	}()
}

func dockerPruneOf(view int) (session.DockerPrune, bool) {
	switch view {
	case dockerImages:
		return session.PruneImages, true
	case dockerNetworks:
		return session.PruneNetworks, true
	case dockerVolumes:
		return session.PruneVolumes, true
	}
	return "", false
}

func dockerPruneLabel(m locales.Messages, p session.DockerPrune) string {
	switch p {
	case session.PruneNetworks:
		return m.DockerPruneNetworks()
	case session.PruneVolumes:
		return m.DockerPruneVolumes()
	}
	return m.DockerPruneImages()
}

// composeTree is the outline: projects and containers that belong to none
// at the top, a project's containers beneath it.
func composeTree(groups []session.ComposeGroup) (roots []dockerItem, children func(dockerItem) []dockerItem, rowOf map[string]dockerRow) {
	rowOf = map[string]dockerRow{}
	kids := map[dockerItem][]dockerItem{}
	for _, g := range groups {
		if g.Project() {
			p := dockerItem{project: g.Compose.Name}
			roots = append(roots, p)
			rowOf[dockerKey(p)] = dockerRow{group: true, g: g}
			var ch []dockerItem
			for _, ct := range g.Containers {
				it := dockerItem{id: ct.ID, project: g.Compose.Name}
				ch = append(ch, it)
				rowOf[dockerKey(it)] = dockerRow{ct: ct}
			}
			kids[p] = ch
			continue
		}
		ct := g.Containers[0]
		it := dockerItem{id: ct.ID}
		roots = append(roots, it)
		rowOf[dockerKey(it)] = dockerRow{ct: ct}
	}
	children = func(it dockerItem) []dockerItem { return kids[it] }
	return roots, children, rowOf
}

// openNewCompose opens a project the first time it is seen, and leaves one
// the user closed shut.
func (a *App) openNewCompose(roots []dockerItem) {
	d := a.docker
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	if d.ctrOpen == nil {
		d.ctrOpen = ui.NewSet[string]()
	}
	for _, it := range roots {
		if it.id != "" || d.seen[it.project] {
			continue
		}
		d.seen[it.project] = true
		d.ctrOpen.Add(dockerKey(it))
	}
}

func composeTint(tok theme.Tokens, g session.ComposeGroup) style.Color {
	run := 0
	for _, ct := range g.Containers {
		if ct.State == "running" {
			run++
		}
	}
	switch {
	case run > 0 && run == len(g.Containers):
		return tok.Success
	case run == 0:
		return tok.TextMuted
	}
	return tok.Warning
}

func (a *App) composeGroupCell(m locales.Messages, tok theme.Tokens, g session.ComposeGroup, col int, muted style.Attr) {
	switch col {
	case 0:
		ui.Icon(icons.Compose.SVG).Style(style.Width(14), style.Height(14), style.NoShrink(true), style.TextColor(composeTint(tok, g)))
		ui.Text(g.Compose.Name).Style(style.FontSize(theme.Footnote), style.FontWeight(600), style.SingleLine(true))
	case 1:
		label := unixBase(g.Compose.Dir)
		tip := g.Compose.Dir
		if len(g.Compose.Files) > 0 {
			label = unixBase(g.Compose.Files[0])
			tip = strings.Join(g.Compose.Files, ", ")
		}
		if label == "" {
			label = m.DockerComposeFile()
		}
		text := ui.Text(label).Style(style.FontSize(theme.Footnote), style.SingleLine(true), muted)
		if tip != "" {
			text.Tooltip(tip)
		}
	case 2:
		run := 0
		for _, ct := range g.Containers {
			if ct.State == "running" {
				run++
			}
		}
		ui.Text(m.DockerComposeRunning(strconv.Itoa(run), strconv.Itoa(len(g.Containers)))).Style(style.FontSize(theme.Footnote), style.SingleLine(true), muted)
	}
}

// unixBase is the last piece of a remote path. filepath.Base would keep a
// Unix path whole on Windows.
func unixBase(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 && i < len(p)-1 {
		return p[i+1:]
	}
	return p
}

func (a *App) composeCard(m locales.Messages, tok theme.Tokens, tc *conn, g session.ComposeGroup) {
	comp := g.Compose
	a.contentCard(tok).Style(style.Width(style.Fill), style.Padding(theme.Space(3)), style.Gap(theme.Space(2))).Children(func() {
		run := 0
		for _, ct := range g.Containers {
			if ct.State == "running" {
				run++
			}
		}
		ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Width(style.Fill)).Children(func() {
			softTile(icons.Compose, composeTint(tok, g), 22)
			ui.Column().Style(style.Gap(1), style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
				ui.Text(comp.Name).Style(style.FontSize(theme.Body), style.FontWeight(600), style.SingleLine(true))
				ui.Text(m.DockerComposeRunning(strconv.Itoa(run), strconv.Itoa(len(g.Containers)))).Style(style.FontSize(theme.Caption), style.TextColor(tok.TextMuted), style.SingleLine(true))
			})
		})
		dir, files := comp.Dir, strings.Join(comp.Files, ", ")
		if dir == "" {
			dir = m.MetricsDash()
		}
		if files == "" {
			files = m.MetricsDash()
		}
		facts(tok, a.termFamily(), m.DockerComposeDir(), dir, m.DockerComposeFile(), files)
		a.composeButtons(m, tc, comp)
	})
}

// composeButtons are the compose commands, on a project's card.
func (a *App) composeButtons(m locales.Messages, tc *conn, comp session.Compose) {
	d := a.docker
	ui.Row().Key("projacts").Style(style.Gap(2), style.Align(style.Center), style.Width(style.Fill)).Children(func() {
		busy := func() bool { return d.busy != "" || !session.ComposeOK(comp) }
		liveIconButton(func() IconButton { return IconButton{Icon: icons.Resume, Label: m.DockerComposeUp(), Disabled: busy()} }, func() {
			a.dockerCompose(tc, session.ComposeUp, comp)
		})
		liveIconButton(func() IconButton {
			return IconButton{Icon: icons.Reconnect, Label: m.DockerComposeRestart(), Disabled: busy()}
		}, func() {
			a.dockerCompose(tc, session.ComposeRestart, comp)
		})
		liveIconButton(func() IconButton { return IconButton{Icon: icons.Halt, Label: m.DockerComposeStop(), Disabled: busy()} }, func() {
			a.dockerCompose(tc, session.ComposeStop, comp)
		})
		liveIconButton(func() IconButton {
			return IconButton{Icon: icons.Resume, Label: m.DockerComposeStart(), Disabled: busy()}
		}, func() {
			a.dockerCompose(tc, session.ComposeStart, comp)
		})
		IconButton{Icon: icons.Logs, Label: m.DockerComposeLogs()}.Show(func() {
			a.composeLogs(tc, comp)
		})
		ui.Spacer()
		show(func() bool { return d.busy != "" }, func() {
			ui.Spinner()
		})
		liveIconButton(func() IconButton {
			return IconButton{Icon: icons.Delete, Label: m.DockerComposeDown(), Danger: true, Disabled: busy()}
		}, func() {
			d.confirm, d.confirmRef, d.confirmImg, d.confirmCompose = true, comp.Name, false, true
			d.confirmComp, d.confirmPrune = comp, ""
		})
	})
}

// composeEntries are the compose commands of a project's menu.
func (a *App) composeEntries(m locales.Messages, tc *conn, comp session.Compose) []menuEntry {
	d := a.docker
	off := d.busy != "" || !session.ComposeOK(comp)
	return []menuEntry{
		{Icon: icons.Resume, Label: m.DockerComposeUp(), Disabled: off, Do: func() { a.dockerCompose(tc, session.ComposeUp, comp) }},
		{Icon: icons.Delete, Label: m.DockerComposeDown(), Danger: true, Disabled: off, Do: func() {
			d.confirm, d.confirmRef, d.confirmImg, d.confirmCompose = true, comp.Name, false, true
			d.confirmComp, d.confirmPrune = comp, ""
		}},
		{Icon: icons.Reconnect, Label: m.DockerComposeRestart(), Disabled: off, Do: func() { a.dockerCompose(tc, session.ComposeRestart, comp) }},
		{Icon: icons.Halt, Label: m.DockerComposeStop(), Disabled: off, Do: func() { a.dockerCompose(tc, session.ComposeStop, comp) }},
		{Icon: icons.Resume, Label: m.DockerComposeStart(), Disabled: off, Do: func() { a.dockerCompose(tc, session.ComposeStart, comp) }},
		menuSep,
		{Icon: icons.Logs, Label: m.DockerComposeLogs(), Disabled: !session.ComposeOK(comp), Do: func() { a.composeLogs(tc, comp) }},
	}
}

func (a *App) networksView(m locales.Messages, tok theme.Tokens, tc *conn) {
	a.dockerObjects(m, tok, tc, true)
}

func (a *App) volumesView(m locales.Messages, tok theme.Tokens, tc *conn) {
	a.dockerObjects(m, tok, tc, false)
}

// dockerObjects is the networks list, or the volumes list: a click opens
// docker inspect.
func (a *App) dockerObjects(m locales.Messages, tok theme.Tokens, tc *conn, networks bool) {
	d := a.docker
	show(func() bool {
		if networks {
			return len(d.info.Networks) == 0
		}
		return len(d.info.Volumes) == 0
	}, func() {
		if networks {
			panelNote(tok, m.DockerNoNetworks())
			return
		}
		panelNote(tok, m.DockerNoVolumes())
	}, func() {
		sel := &d.volSel
		kind := session.InspectVolume
		if networks {
			sel, kind = &d.netSel, session.InspectNetwork
		}
		open := func(name string) { a.dockerInspect(tc, kind, name, name) }
		if networks {
			openChosen(sel, &d.inspectOpen, func() []session.Network { return d.info.Networks }, func(v session.Network) string { return v.Name }, func(v session.Network) { open(v.Name) })
			cols := []ui.TableColumn{{Title: m.ColName(), MinWidth: 120}, {Title: m.DockerColDriver(), Width: 80}, {Title: m.DockerColScope(), Width: 72}}
			keepAccent(ui.Table(val(func() []session.Network { return d.info.Networks }), func(v session.Network) string { return v.Name }, cols, func(nw session.Network, col int) {
				muted := style.Dynamic(val(func() style.Attr {
					if d.netSel == nw.Name {
						return style.TextColor(tok.AccentText)
					}
					return style.TextColor(tok.TextMuted)
				}))
				tip := nw.Name
				if nw.ID != "" {
					tip += " · " + shortID(nw.ID)
				}
				cell := ui.Row().Style(style.Align(style.Center), style.Grow(1), style.MinWidth(0), style.AlignSelf(style.Stretch)).Children(func() {
					switch col {
					case 0:
						ui.Text(nw.Name).Style(style.FontSize(theme.Footnote), style.SingleLine(true)).Tooltip(tip)
					case 1:
						ui.Text(orDash(m, nw.Driver)).Style(style.FontSize(theme.Footnote), style.SingleLine(true), muted)
					case 2:
						ui.Text(orDash(m, nw.Scope)).Style(style.FontSize(theme.Footnote), style.SingleLine(true), muted)
					}
				})
				a.contextMenu(cell, func() []menuEntry {
					return []menuEntry{{Icon: icons.Info, Label: m.DockerInspect(), Do: func() { open(nw.Name) }}}
				})
			}).Select(bind(sel)).OnActivate(func(v session.Network) { open(v.Name) }).RoundRows()).Style(style.Grow(1), style.Shrink(1), style.MinHeight(0), style.Width(style.Fill))
			return
		}
		openChosen(sel, &d.inspectOpen, func() []session.Volume { return d.info.Volumes }, func(v session.Volume) string { return v.Name }, func(v session.Volume) { open(v.Name) })
		cols := []ui.TableColumn{{Title: m.ColName(), MinWidth: 120}, {Title: m.DockerColDriver(), Width: 80}, {Title: m.DockerColScope(), Width: 72}}
		keepAccent(ui.Table(val(func() []session.Volume { return d.info.Volumes }), func(v session.Volume) string { return v.Name }, cols, func(vol session.Volume, col int) {
			muted := style.Dynamic(val(func() style.Attr {
				if d.volSel == vol.Name {
					return style.TextColor(tok.AccentText)
				}
				return style.TextColor(tok.TextMuted)
			}))
			tip := vol.Name
			if vol.Mountpoint != "" {
				tip += " · " + vol.Mountpoint
			}
			cell := ui.Row().Style(style.Align(style.Center), style.Grow(1), style.MinWidth(0), style.AlignSelf(style.Stretch)).Children(func() {
				switch col {
				case 0:
					ui.Text(vol.Name).Style(style.FontSize(theme.Footnote), style.SingleLine(true)).Tooltip(tip)
				case 1:
					ui.Text(orDash(m, vol.Driver)).Style(style.FontSize(theme.Footnote), style.SingleLine(true), muted)
				case 2:
					ui.Text(orDash(m, vol.Scope)).Style(style.FontSize(theme.Footnote), style.SingleLine(true), muted)
				}
			})
			a.contextMenu(cell, func() []menuEntry {
				return []menuEntry{{Icon: icons.Info, Label: m.DockerInspect(), Do: func() { open(vol.Name) }}}
			})
		}).Select(bind(sel)).OnActivate(func(v session.Volume) { open(v.Name) }).RoundRows()).Style(style.Grow(1), style.Shrink(1), style.MinHeight(0), style.Width(style.Fill))
	})
}

// dockerInspectView is the sheet of docker inspect for an image, a
// network or a volume.
func (a *App) dockerInspectView(m locales.Messages, tok theme.Tokens, tc *conn) {
	c := ui.Current()
	anew(func() *dockerState { return a.docker }, func(d *dockerState) {
		show(func() bool { return d.inspectOpen }, func() {
			modal(&d.inspectOpen, func(panel ui.Element) {
				sheet(panel, tok)
				ui.Column().Style(style.Gap(12), style.Width(720)).Children(func() {
					ui.Row().Style(style.Gap(12), style.Align(style.Center), style.Width(style.Fill)).Children(func() {
						tile(icons.Info, theme.Brand, 36)
						ui.Column().Style(style.Gap(2), style.Grow(1), style.Shrink(1)).Children(func() {
							anew(func() string { return m.DockerInspectOf(d.inspectName) }, func(v string) {
								sheetTitle(v)
							})
							ui.Text(m.DockerInspect()).Style(style.FontSize(theme.Caption), style.TextColor(tok.TextMuted))
						})
						show(func() bool { return d.inspectBusy }, func() {
							ui.Spinner()
						})
						liveIconButton(func() IconButton { return IconButton{Icon: icons.Refresh, Label: m.Refresh(), Disabled: d.inspectBusy} }, func() {
							a.dockerInspect(tc, d.inspectKind, d.inspectRef, d.inspectName)
						})
					})
					ui.ScrollView().Key("inspect").Style(style.Height(420), style.Width(style.Fill), style.Radius(theme.RadiusControl), style.Background(tok.Fill)).Children(func() {
						text := func() string {
							text := d.inspectText
							switch {
							case d.inspectErr != "":
								text = d.inspectErr
							case !d.inspectBusy && strings.TrimSpace(text) == "":
								text = m.DockerNoInspect()
							}
							return text
						}
						t := ui.Text(val(text)).Style(style.FontSize(theme.Caption), style.Padding(10, 12)).Selectable()
						t.Style(style.Dynamic(val(func() style.Attr {
							if a.fonts.term != "" {
								return style.Of(style.Font(a.fonts.term))
							}
							return style.Of()
						})))
					})
					ui.Row().Style(style.Gap(8)).Children(func() {
						ui.Spacer()
						pill(m.Copy(), false, false, func() bool { return d.inspectBusy || d.inspectText == "" }, func() {
							c.WriteClipboard(d.inspectText)
							c.AddToast(ui.Toast{Title: m.Copied(), Type: "success"})
						})
						pill(m.Close(), true, false, false, func() {
							d.inspectOpen = false
						})
					})
				})
			})
		})
	})
}
