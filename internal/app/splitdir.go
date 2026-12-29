package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
)

// splitDir takes the current folder only from the pane being split.
// key is the new SSH connection's pool key: a saved host may have been
// edited since this pane opened, including its login or jump hosts.
func (c *conn) splitDir(h assets.Host, key string) string {
	if c.kind != layout.Terminal || c.s == nil || c.host.ID != h.ID || c.container || c.dockerTarget != nil {
		return ""
	}
	st := c.s.Status()
	if st.State != session.Connected {
		return ""
	}
	dir, host := c.s.Term.CwdReport()
	if isLocal(h.ID) {
		return localSplitDir(dir, host)
	}
	if !hasSSH(h) || h.Tmux != "" || !c.keepsDir() || c.s.Config().Key != key {
		return ""
	}
	if dir == "" {
		dir = c.probedDir(st.Connects)
	} else if !c.splitHost(host, st.Connects) {
		return ""
	}
	if !validDirText(dir) {
		return ""
	}
	return followDir(dir)
}

// Only a successful probe of this shell since the last Enter can stand
// in for a missing report.
func (c *conn) probedDir(connects int) string {
	if c.probeConn != connects || c.probe != probeIdle || c.probeOK == 0 || c.probeMiss != 0 || c.probeEnters != c.s.Enters() {
		return ""
	}
	return c.cwd
}

// splitHost never trusts a name pinned by cwdOnHost after hostname
// failed. A directory typed into another shell needs a verified match.
func (c *conn) splitHost(host string, connects int) bool {
	return host == "" || strings.EqualFold(host, "localhost") || sameHostName(host, c.host.Address) ||
		c.nameConn == connects && c.nameAsk == nameKnown && sameHostName(host, c.name)
}

// localSplitDir accepts an existing directory on this computer. It goes
// directly to the PTY as a working directory, never through shell input.
func localSplitDir(raw, host string) string {
	if raw == "" || !validDirText(raw) {
		return ""
	}
	if host != "" && !strings.EqualFold(host, "localhost") {
		name, err := os.Hostname()
		if err != nil || !sameHostName(name, host) {
			return ""
		}
	}
	dir := raw
	if runtime.GOOS == "windows" {
		// OSC 7 represents a local drive as file:///C:/path.
		dir = strings.TrimPrefix(dir, "/")
		if len(dir) < 3 || dir[1] != ':' {
			return ""
		}
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	dir = filepath.Clean(dir)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}
