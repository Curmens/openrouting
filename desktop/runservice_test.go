package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func runTestBrief() BriefFields {
	return BriefFields{Task: " inspect ", Context: " notes ", DoneWhen: " reported ", Budget: " one pass ", Evidence: " findings "}
}

func TestRunBriefText(t *testing.T) {
	f := runTestBrief()
	want := "Task: inspect\nContext: notes\nDone when: reported\nBudget: one pass\nEvidence required: findings\n"
	if got := f.Text(); got != want {
		t.Fatalf("Text() = %q, want %q", got, want)
	}
	f.Context = " \t\n"
	want = strings.ReplaceAll(want, "Context: notes\n", "")
	if got := f.Text(); got != want {
		t.Fatalf("Text() = %q after blanking Context, want %q", got, want)
	}
}

func TestRunCheckAndKinds(t *testing.T) {
	t.Setenv("OPENROUTING_HOME", t.TempDir())
	root := t.TempDir()
	s := NewRunService()
	check, err := s.Check(root, BriefFields{})
	if err != nil || check.Problem != "the brief is empty" {
		t.Fatalf("blank Check = %+v, %v", check, err)
	}
	f := runTestBrief()
	f.Budget = ""
	check, err = s.Check(root, f)
	if err != nil || !strings.Contains(check.Problem, "Budget") || strings.Contains(check.Problem, "\n") {
		t.Fatalf("Check without Budget = %+v, %v", check, err)
	}
	kinds, err := s.Kinds(root)
	if err != nil || len(kinds) == 0 {
		t.Fatalf("Kinds = %+v, %v", kinds, err)
	}
	for _, kind := range kinds {
		if kind.Name == "review" && kind.Mode == "read" {
			return
		}
	}
	t.Fatalf("no read-mode review kind in %+v", kinds)
}

type recordedRunEvent struct {
	name string
	data any
}

func runTestService(t *testing.T, script string) (*RunService, string, <-chan recordedRunEvent) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix shell")
	}
	t.Setenv("OPENROUTING_HOME", t.TempDir())
	root := t.TempDir()
	s := NewRunService()
	s.poll = 10 * time.Millisecond
	s.command = func(_ string, _ ...string) (*exec.Cmd, error) { return exec.Command("sh", "-c", script), nil }
	events := make(chan recordedRunEvent, 16)
	s.emit = func(name string, data any) { events <- recordedRunEvent{name, data} }
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	return s, root, events
}

func nextRunEvent(t *testing.T, events <-chan recordedRunEvent) recordedRunEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a run event")
		return recordedRunEvent{}
	}
}

func TestRunStartAndSnapshot(t *testing.T) {
	s, root, events := runTestService(t, `cat >"$OUT"; echo "openroute: route x"; echo "STATUS: DONE"; exit 0`)
	out := filepath.Join(root, "stdin")
	t.Setenv("OUT", out)
	command := s.command
	s.command = func(gotRoot string, args ...string) (*exec.Cmd, error) {
		if gotRoot != root || !reflect.DeepEqual(args, []string{"run", "review", "--dry-run"}) {
			t.Fatalf("command root = %q, args = %q", gotRoot, args)
		}
		return command(gotRoot, args...)
	}
	f := runTestBrief()
	id, err := s.Start(root, "review", f, true)
	if err != nil {
		t.Fatal(err)
	}
	var lines []RunLine
	for {
		event := nextRunEvent(t, events)
		if event.name == "run:done" {
			done, ok := event.data.(RunDone)
			if !ok || done.ID != id || done.Code != 0 || done.Status != "DONE" || !done.Preview {
				t.Fatalf("unexpected run:done: %+v", event.data)
			}
			break
		}
		output, ok := event.data.(RunOutput)
		if event.name != "run:output" || !ok || output.ID != id {
			t.Fatalf("unexpected output event: %+v", event)
		}
		lines = append(lines, output.Lines...)
	}
	want := []RunLine{{Text: "openroute: route x"}, {Text: "STATUS: DONE"}}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("output lines = %+v, want %+v", lines, want)
	}
	if stdin, err := os.ReadFile(out); err != nil || string(stdin) != f.Text() {
		t.Fatalf("child stdin = %q, err = %v; want %q", stdin, err, f.Text())
	}
	snapshot, err := s.Snapshot(id)
	if err != nil || snapshot.Done == nil || snapshot.Done.Status != "DONE" || !reflect.DeepEqual(snapshot.Lines, want) {
		t.Fatalf("Snapshot = %+v, %v", snapshot, err)
	}
}

func TestRunCancelAndRejectConcurrentStart(t *testing.T) {
	s, root, events := runTestService(t, `trap "exit 130" INT; echo ready; while :; do sleep 0.1; done`)
	f := runTestBrief()
	id, err := s.Start(root, "review", f, false)
	if err != nil {
		t.Fatal(err)
	}
	ready := nextRunEvent(t, events)
	output, ok := ready.data.(RunOutput)
	if ready.name != "run:output" || !ok || !reflect.DeepEqual(output.Lines, []RunLine{{Text: "ready"}}) {
		t.Fatalf("expected child readiness, got %+v", ready)
	}
	if _, err := s.Start(root, "review", f, false); err == nil || err.Error() != "a run is in progress" {
		t.Fatalf("second Start error = %v", err)
	}
	if err := s.Cancel(id); err != nil {
		t.Fatal(err)
	}
	event := nextRunEvent(t, events)
	done, ok := event.data.(RunDone)
	if event.name != "run:done" || !ok || done.ID != id || done.Code != 130 || !done.Cancelled || done.Meaning != "cancelled" {
		t.Fatalf("unexpected cancellation event: %+v", event)
	}
}

func TestRunStartRejectsUnknownKindAndMissingRoot(t *testing.T) {
	t.Setenv("OPENROUTING_HOME", t.TempDir())
	root := t.TempDir()
	s := NewRunService()
	s.command = func(string, ...string) (*exec.Cmd, error) {
		t.Fatal("command called for invalid start")
		return nil, nil
	}
	f := runTestBrief()
	if _, err := s.Start(root, "not-a-kind", f, false); err == nil || !strings.Contains(err.Error(), "unknown kind") {
		t.Fatalf("Start with unknown kind error = %v", err)
	}
	if _, err := s.Start(filepath.Join(root, "missing"), "review", f, false); err == nil || !strings.Contains(err.Error(), "not an existing directory") {
		t.Fatalf("Start with missing root error = %v", err)
	}
}
