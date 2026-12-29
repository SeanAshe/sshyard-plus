package app

import (
	"context"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The switch keeps its one-click behaviour. Only an explicit menu choice
// allows typing into a shell. A new choice invalidates pending probes even
// when the very same terminal is selected again.
func (fs *filesState) setFollow(on bool, target *folderTerminal) {
	fs.noFollow, fs.twoWay = !on, target
	fs.followed, fs.echoes = "", nil
}

func (a *App) followControls(fc *conn, m locales.Messages, focus func()) ui.Element {
	fs := fc.fs
	return ui.Row().Style(style.Align(style.Center)).Children(func() {
		liveIconButton(func() IconButton {
			label := m.FollowTerminal()
			if fs.twoWay != nil {
				label = m.FollowBoth()
			}
			return IconButton{Icon: icons.Follow, On: icons.FollowOn, Label: label, Active: !fs.noFollow, Toggle: true, Size: Tiny}
		}, func() {
			focus()
			fs.setFollow(fs.noFollow, nil)
		})
		a.menuButton("follow:"+strconv.Itoa(fc.id), func() IconButton {
			return IconButton{Icon: icons.Collapse, Label: m.FollowMode(), Active: fs.twoWay != nil, Size: Tiny}
		}, func() []menuEntry { return a.followModes(fc, m) })
	})
}

func (a *App) followModes(fc *conn, m locales.Messages) []menuEntry {
	fs := fc.fs
	targets := a.folderTerminals(fc)
	both := a.terminalChoice(m.FollowBoth(), targets, func(target folderTerminal) {
		if a.canOpenFolder(fc, target) {
			fs.setFollow(true, &target)
		}
	})
	both.Note = m.FollowBothHint()
	if both.Disabled {
		both.Note = m.FollowNeedsTerminal()
	}
	if target := fs.twoWay; target != nil {
		both.Checked = true
		both.InlineNote = a.paneName(target.term)
		for i := range both.Sub {
			both.Sub[i].Checked = targets[i] == *target
		}
	}
	return []menuEntry{
		{Icon: icons.Close, Label: m.FollowOff(), Checked: fs.noFollow, Do: func() { fs.setFollow(false, nil) }},
		{Icon: icons.Follow, Label: m.FollowFromTerminal(), Checked: !fs.noFollow && fs.twoWay == nil, Do: func() { fs.setFollow(true, nil) }},
		both,
	}
}

// automaticPrompt is intentionally stricter than the manual action. In
// particular nothing is inserted for a user to review later.
func (a *App) automaticPrompt(tc *conn, connects int) bool {
	if inputReady(tc) != nil || tc.changingDir || a.bc.synced[tc.id] || tc.s.TakenOver() {
		return false
	}
	if tc.s.LastOutput().IsZero() || tc.s.LastInput().After(tc.s.LastOutput()) || tc.tv.suggest.typed != 0 {
		return false
	}
	t := tc.s.Term
	sig := t.PromptSignal()
	if sig.CmdRunning || sig.PasteSeen && !t.Modes().BracketedPaste || !tc.splitHost(t.CwdHost(), connects) {
		return false
	}
	return tc.tv.suggest.lineState(t) == lineEmpty
}

// followNavigation captures the choice and the prompt at the user's action.
// The caller invokes the result only for the latest successful listing.
func (a *App) followNavigation(fc *conn, dir string) func() {
	fs := fc.fs
	target := fs.twoWay
	if target == nil || dir == fs.remote.dir || !terminalFolder(dir) {
		return nil
	}
	tc := target.term
	// The screen may still show the old prompt before the previous cd
	// has been echoed. Do not reuse it.
	if n := len(fs.echoes); n > 0 && tc.s.LastOutput().Before(fs.echoes[n-1].sent) {
		return nil
	}
	mark, cwd := tc.s.PromptInput(), tc.cwdSeq
	valid := func() bool {
		return fs.twoWay == target && a.following(fc) && a.canOpenFolder(fc, *target) &&
			tc.cwdSeq == cwd && tc.cwd != dir && tc.s.PromptInput() == mark && a.automaticPrompt(tc, target.connects)
	}
	if !valid() {
		return nil
	}
	return func() {
		if !valid() {
			return
		}
		seq := fs.remote.listSeq
		go a.probeFolderShell(tc, func() {
			if seq == fs.remote.listSeq && fs.remote.dir == dir && valid() {
				a.sendFolder(fs, dir, mark)
			}
		})
	}
}

// A busybox executable might be any of its applets. Unknown shells,
// foreground programs, failed or stale probes all leave the input alone.
func (a *App) probeFolderShell(tc *conn, run func()) {
	ctx, cancel := context.WithTimeout(context.Background(), cdProbeTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	shell, err := tc.s.ProbeIdleShell(ctx)
	if err != nil || familyOf(shell) == shellOther || path.Base(shell) == "busybox" {
		return
	}
	a.post(func() {
		if time.Now().Before(deadline) {
			run()
		}
	})
}

// Send directly to the captured shell, without focusing it or broadcasting.
func (a *App) sendFolder(fs *filesState, dir string, mark session.PromptInput) {
	tc := fs.twoWay.term
	payload, err := snippetBytes(" "+session.CdCommand(dir), true, tc.s.Term.Modes())
	if err != nil {
		a.snippetSendResult(err)
		return
	}
	echo := folderEcho{dir, tc.s.LastInput(), time.Now()}
	if tc.s.SendAtPrompt(mark, payload, func(err error) {
		if err != nil {
			a.post(func() {
				fs.echoes = slices.DeleteFunc(fs.echoes, func(e folderEcho) bool { return e == echo })
				a.snippetSendResult(err)
			})
		}
	}) {
		fs.expireEchoes(echo.input)
		fs.echoes = append(fs.echoes, echo)
		tc.tv.suggest.reset(tc.s.Term)
	}
}

// A delayed report of an earlier cd should not undo a newer Files navigation.
// Match only sent paths until intervening input or one CWD probe cycle.
type folderEcho struct {
	dir         string
	input, sent time.Time
}

func (fs *filesState) expireEchoes(input time.Time) {
	fs.echoes = slices.DeleteFunc(fs.echoes, func(e folderEcho) bool {
		return e.input != input || time.Since(e.sent) > probeEvery+hostnameTimeout
	})
}

func (fs *filesState) folderEcho(lead *conn) bool {
	if len(fs.echoes) == 0 {
		return false
	}
	fs.expireEchoes(lead.s.LastInput())
	i := slices.IndexFunc(fs.echoes, func(e folderEcho) bool { return e.dir == lead.cwd })
	if i < 0 {
		fs.echoes = nil
		return false
	}
	fs.echoes = slices.Delete(fs.echoes, 0, i+1)
	return true
}
