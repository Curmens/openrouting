package runproc

import (
	"os/exec"
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestCleanLine(t *testing.T) {
	for in, want := range map[string]string{
		"working\r\x1b[32mok\x1b[0m\n": "ok",
		"a\tb\r\n":                     "a    b",
		"\x1b]0;title\x07text":         "text",
		"bell\x07":                     "bell",
	} {
		if got := CleanLine(in); got != want {
			t.Errorf("CleanLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	p, err := Start(exec.Command("sh", "-c", `cat; printf 'stderr' >&2; exit 3`), "stdout\n")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop(0) })
	select {
	case <-p.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("child did not finish")
	}
	lines, exited := p.Take()
	if !exited || len(lines) != 2 {
		t.Fatalf("Take() = %v, %v; want two lines and exited", lines, exited)
	}
	want := map[Line]bool{{Text: "stdout"}: true, {Text: "stderr", Stderr: true}: true}
	for _, line := range lines {
		if !want[line] {
			t.Errorf("unexpected line: %+v", line)
		}
		delete(want, line)
	}
	if code, err := p.Result(); code != 3 || err != nil {
		t.Errorf("Result() = %d, %v; want 3, nil", code, err)
	}
}

func TestStartInteractive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	p, stdin, err := StartInteractive(exec.Command("/bin/sh", "-c", `printf 'Code: '; read x; echo "got $x"`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		p.Stop(0)
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		lines, exited := p.Take()
		if slices.Contains(lines, Line{Text: "Code: "}) {
			break
		}
		if exited || time.Now().After(deadline) {
			t.Fatal("child did not emit the prompt before receiving input")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := stdin.Write([]byte("abc\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("child did not finish")
	}
	lines, _ := p.Take()
	if !slices.Contains(lines, Line{Text: "got abc"}) {
		t.Errorf("Take() = %v; want a line with %q", lines, "got abc")
	}
	if code, err := p.Result(); code != 0 || err != nil {
		t.Errorf("Result() = %d, %v; want 0, nil", code, err)
	}
}

func TestStartInteractiveEOF(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	p, stdin, err := StartInteractive(exec.Command("/bin/sh", "-c", `read x || echo eof`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop(0) })
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("child did not finish after stdin closed")
	}
	lines, _ := p.Take()
	if !slices.Contains(lines, Line{Text: "eof"}) {
		t.Errorf("Take() = %v; want a line with %q", lines, "eof")
	}
}

func TestStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	p, err := Start(exec.Command("sh", "-c", `trap "exit 130" INT; echo ready; while :; do sleep 0.1; done`), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop(0) })
	deadline := time.Now().Add(3 * time.Second)
	for {
		lines, exited := p.Take()
		if len(lines) == 1 && lines[0] == (Line{Text: "ready"}) && !exited {
			break
		}
		if exited || time.Now().After(deadline) {
			t.Fatal("child did not install its interrupt trap")
		}
		time.Sleep(10 * time.Millisecond)
	}
	timeout := time.After(3 * time.Second)
	p.Stop(3 * time.Second)
	select {
	case <-timeout:
		t.Fatal("child did not stop within 3 seconds")
	default:
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("child not done after Stop")
	}
	if code, err := p.Result(); code != 130 || err != nil || !p.Cancelled() {
		t.Errorf("Result() = %d, %v; Cancelled() = %v; want 130, nil, true", code, err, p.Cancelled())
	}
}

func TestExitMeaning(t *testing.T) {
	if got := ExitMeaning(130, true); got != "cancelled" {
		t.Errorf("ExitMeaning(130, true) = %q", got)
	}
	if got := ExitMeaning(4, false); got != "every backend was unavailable" {
		t.Errorf("ExitMeaning(4, false) = %q", got)
	}
}

func TestStatusOf(t *testing.T) {
	lines := []Line{{Text: "STATUS: BLOCKED", Stderr: true}, {Text: "STATUS: DONE"}}
	if got := StatusOf(lines); got != "DONE" {
		t.Errorf("StatusOf(%v) = %q; want DONE", lines, got)
	}
	if got := StatusOf(lines[:1]); got != "" {
		t.Errorf("StatusOf(%v) = %q; want empty status", lines[:1], got)
	}
}
