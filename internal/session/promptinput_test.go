package session

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPromptInputUnchanged(t *testing.T) {
	var out bytes.Buffer
	s := New(Config{}, Options{}, 80, 24)
	s.status.State = Connected
	s.stdin = &serializedInput{WriteCloser: nopWriteCloser{&out}, inAt: &s.inAt, enters: &s.enters, userEnters: &s.userEnters}
	payload := []byte(" cd '/srv'\r")
	written := make(chan error, 1)
	send := func(mark PromptInput) bool {
		return s.SendAtPrompt(mark, payload, func(err error) { written <- err })
	}
	mark := s.PromptInput()
	if _, err := s.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if send(mark) {
		t.Fatal("wrote over a keystroke")
	}
	mark = s.PromptInput()
	s.Term.WriteString("x")
	if send(mark) {
		t.Fatal("wrote after output changed")
	}
	mark = s.PromptInput()
	s.stdin.mu.Lock()
	busy := send(mark)
	s.stdin.mu.Unlock()
	if busy {
		t.Fatal("queued behind a busy writer")
	}
	if !send(mark) {
		t.Fatal("unchanged prompt refused")
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "x"+string(payload) || s.Enters() != 1 || s.UserEnters() != 0 {
		t.Fatalf("input %q, enters %d, user enters %d", got, s.Enters(), s.UserEnters())
	}
	if send(mark) {
		t.Fatal("accepted a stale prompt twice")
	}
	mark = s.PromptInput()
	s.stdin = &serializedInput{WriteCloser: nopWriteCloser{&out}}
	if send(mark) {
		t.Fatal("redirected the command across a reconnect")
	}
	s.status.State = Exited
	if send(s.PromptInput()) {
		t.Fatal("sent while disconnected")
	}
}

func TestProbeIdleShell(t *testing.T) {
	var reply atomic.Value
	reply.Store("/bin/bash")
	s, _, _, _ := probeServer(t, func(line, mark string) string {
		if !strings.Contains(line, `readlink "$d/exe"`) || !strings.Contains(line, `[ "$6" = "$3" ]`) {
			return mark + " 1  " + mark + "\n"
		}
		return mark + " 0 " + reply.Load().(string) + " " + mark + "\n"
	})
	if shell, err := s.ProbeIdleShell(context.Background()); err != nil || shell != "/bin/bash" {
		t.Fatalf("shell %q: %v", shell, err)
	}
	for _, invalid := range []string{"busy", "idle", "bash", ""} {
		reply.Store(invalid)
		if shell, err := s.ProbeIdleShell(context.Background()); !errors.Is(err, ErrNoShellIdle) || shell != "" {
			t.Errorf("accepted %q: %q %v", invalid, shell, err)
		}
	}
}
