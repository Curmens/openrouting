package main

import (
	"context"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"openrouting/internal/accounts"
	"openrouting/internal/ojson"
)

type loginTestEvent struct {
	name string
	data any
}

func newLoginTestService(t *testing.T, script string) (*LoginService, <-chan loginTestEvent) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires /bin/sh")
	}
	t.Setenv("OPENROUTING_HOME", t.TempDir())
	s := NewLoginService()
	s.command = func(accounts.Account, *ojson.Object) (*exec.Cmd, error) {
		return exec.Command("/bin/sh", "-c", script), nil
	}
	s.check = func(context.Context, accounts.Account, *ojson.Object) accounts.Status {
		return accounts.Status{State: "signed in", Detail: "checked", SignedIn: true}
	}
	events := make(chan loginTestEvent, 16)
	s.emit = func(name string, data any) { events <- loginTestEvent{name, data} }
	s.poll = 5 * time.Millisecond
	return s, events
}

func nextLoginEvent(t *testing.T, events <-chan loginTestEvent) loginTestEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for login event")
		return loginTestEvent{}
	}
}

func TestLoginInteractive(t *testing.T) {
	s, events := newLoginTestService(t, `printf 'Paste code: '; read c; echo "ok $c"`)
	started, err := s.Start("", "claude")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Cancel(started.ID) })
	event := nextLoginEvent(t, events)
	out, ok := event.data.(LoginOutput)
	if event.name != "login:output" || !ok || out.ID != started.ID || !slices.Contains(out.Lines, RunLine{Text: "Paste code: "}) {
		t.Fatalf("unexpected prompt event: %+v", event)
	}
	if _, err := s.Start("", "claude"); err == nil || err.Error() != "a sign-in is already running" {
		t.Fatalf("second Start: %v", err)
	}
	if err := s.Send(started.ID+1, "wrong"); err == nil {
		t.Fatal("Send accepted a wrong ID")
	}
	if err := s.Send(started.ID, "xyz"); err != nil {
		t.Fatal(err)
	}
	event = nextLoginEvent(t, events)
	out, ok = event.data.(LoginOutput)
	if event.name != "login:output" || !ok || out.ID != started.ID || !slices.Contains(out.Lines, RunLine{Text: "ok xyz"}) {
		t.Fatalf("unexpected response event: %+v", event)
	}
	event = nextLoginEvent(t, events)
	want := LoginDone{ID: started.ID, Code: 0, Status: "signed in (checked)", SignedIn: true}
	if done, ok := event.data.(LoginDone); event.name != "login:done" || !ok || done != want {
		t.Fatalf("unexpected completion event: %+v; want %+v", event, want)
	}
}

func TestLoginCancel(t *testing.T) {
	s, events := newLoginTestService(t, `exec sleep 30`)
	started, err := s.Start("", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(started.ID); err != nil {
		t.Fatal(err)
	}
	event := nextLoginEvent(t, events)
	if done, ok := event.data.(LoginDone); event.name != "login:done" || !ok || done.ID != started.ID || !done.Cancelled {
		t.Fatalf("unexpected cancellation event: %+v", event)
	}
}

func TestLoginUnknownBackend(t *testing.T) {
	s, _ := newLoginTestService(t, ":")
	if _, err := s.Start("", "nope"); err == nil || err.Error() != "unknown backend 'nope'" {
		t.Fatalf("Start with unknown backend: %v", err)
	}
}

func TestLoginTerminalCommandDarwin(t *testing.T) {
	cmd, err := terminalCommand("darwin", "/A b/openroute", "/r", "claude-2")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"osascript", "-e", `tell application "Terminal" to do script "OPENROUTE_DESKTOP_CLI=1 '/A b/openroute' '-C' '/r' 'account' 'login' 'claude-2'"`,
		"-e", `tell application "Terminal" to activate`}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("terminal args = %q; want %q", cmd.Args, want)
	}
}

func TestWindowsTerminalRunsTheLoginCommand(t *testing.T) {
	login := exec.Command(`C:\Program Files\nodejs\claude.cmd`, "auth", "login")
	login.Env = []string{"CLAUDE_CONFIG_DIR=C:\\Users\\me\\.claude-2"}
	cmd := windowsTerminal(login)
	want := []string{"cmd", "/c", "start", "openroute sign-in", "cmd", "/k", login.Path, "auth", "login"}
	if strings.Join(cmd.Args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %q, want %q", cmd.Args, want)
	}
	if len(cmd.Env) != 1 || cmd.Env[0] != login.Env[0] {
		t.Fatalf("env = %q", cmd.Env)
	}
}
