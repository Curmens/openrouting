package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeOpenroute stands in for `openroute -C DIR run KIND [--dry-run]`.
const fakeOpenroute = `#!/bin/sh
shift 2
kind="$2"
case "$*" in
*--dry-run*) echo "# kind: $kind"; cat; exit 0;;
esac
if [ "$FAKE_MODE" = slow ]; then
  echo "openroute: $kind -> slow [read]" >&2
  trap 'echo "openroute: interrupted" >&2; exit 130' INT
  while :; do sleep 0.1; done
fi
echo "openroute: $kind -> first [read]" >&2
echo "openroute: first unavailable: looks like a usage/auth limit" >&2
echo "openroute: falling back to the next backend" >&2
echo "openroute: $kind -> second [read]" >&2
cat > "$FAKE_BRIEF"
printf 'working\r\033[32mok\033[0m\n'
echo "STATUS: DONE"
echo "second finished: STATUS DONE in 1.2s" >&2
printf '{"time":"2026-12-11T10:00:00","kind":"%s","backend":"second","model":null,"outcome":"done","status":"DONE","exit":0,"seconds":1.2,"brief_bytes":10,"prompt_bytes":20,"tokens":{"input":5},"fallbacks":["first:unavailable"]}\n' "$kind" >> "$FAKE_LEDGER"
`

// fakeRuns points the model's child runs at fakeOpenroute.
func fakeRuns(t *testing.T, d *driver) (briefFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake openroute is a shell script")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "openroute")
	os.WriteFile(exe, []byte(fakeOpenroute), 0o755)
	briefFile = filepath.Join(dir, "brief.txt")
	os.MkdirAll(filepath.Dir(d.m.project.RunsPath()), 0o755)
	t.Setenv("FAKE_BRIEF", briefFile)
	t.Setenv("FAKE_LEDGER", d.m.project.RunsPath())
	t.Setenv("FAKE_MODE", "")
	d.m.opts.Command = func(args ...string) (*exec.Cmd, error) {
		return exec.Command(exe, append([]string{"-C", d.m.opts.Cwd}, args...)...), nil
	}
	return briefFile
}

// waitRun waits for the child to exit and lets the model take the rest of its output.
func (d *driver) waitRun() {
	d.t.Helper()
	select {
	case <-d.m.run.done:
	case <-time.After(10 * time.Second):
		d.t.Fatal("the run did not finish")
	}
	d.send(runPollMsg{d.m.run.id})
	if !d.m.run.finished {
		d.t.Fatal("the run is not marked finished")
	}
}

func (d *driver) output() string {
	var lines []string
	for _, l := range d.m.run.lines {
		lines = append(lines, l.text)
	}
	return strings.Join(lines, "\n")
}

func TestRunTab(t *testing.T) {
	d, _, _ := start(t, "")
	briefFile := fakeRuns(t, d)
	d.keys("4")
	if !strings.Contains(d.view(), "empty: press e to write one") {
		t.Fatalf("empty brief:\n%s", d.view())
	}
	d.keys("enter")
	if d.m.run != nil || !strings.Contains(d.m.flash, "brief is empty") {
		t.Fatalf("ran an empty brief; flash %q", d.m.flash)
	}

	// Write the brief, leaving Budget out.
	d.keys("e")
	d.typeText("Fix x")
	if !strings.Contains(d.view(), "12 bytes · aim for under 6000 · limit 10000") {
		t.Fatalf("no live size:\n%s", d.view())
	}
	d.keys("enter")
	d.typeText("a.go:1")
	d.keys("enter")
	d.typeText("tests pass")
	d.keys("enter", "enter")
	d.typeText("output")
	d.keys("enter")
	if d.m.form != nil {
		t.Fatalf("brief form still open:\n%s", d.view())
	}
	if !strings.Contains(d.m.flash, "missing Budget:") || !strings.Contains(d.view(), "Budget: missing") {
		t.Fatalf("missing field not reported; flash %q\n%s", d.m.flash, d.view())
	}
	d.keys("enter")
	if d.m.run != nil {
		t.Fatal("ran a brief without Budget")
	}

	// Fill in Budget; esc keeps what was typed.
	d.keys("e", "enter", "enter", "enter")
	d.typeText("2 tries")
	d.keys("esc")
	want := "Task: Fix x\nContext: a.go:1\nDone when: tests pass\nBudget: 2 tries\nEvidence required: output\n"
	if got := d.m.brief.text(); got != want {
		t.Fatalf("brief:\n%q\nwant\n%q", got, want)
	}

	// Preview.
	d.keys("p")
	d.waitRun()
	if !d.m.run.preview || !strings.Contains(d.output(), "# kind: review") || !strings.Contains(d.output(), "Task: Fix x") {
		t.Fatalf("preview output:\n%s", d.output())
	}
	if !strings.Contains(d.m.flash, "nothing was sent") {
		t.Fatalf("preview flash %q", d.m.flash)
	}
	d.keys("esc")
	if !strings.Contains(d.view(), "Last preview") {
		t.Fatalf("no last preview line:\n%s", d.view())
	}

	// Run (review is read mode, so no question).
	d.keys("enter")
	d.waitRun()
	out := d.output()
	for _, w := range []string{"openroute: review -> first [read]", "falling back to the next backend", "\nok\n", "STATUS: DONE", "second finished"} {
		if !strings.Contains(out, w) {
			t.Fatalf("output lacks %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, "working") || strings.Contains(out, "\x1b") {
		t.Fatalf("carriage return or escapes kept:\n%q", out)
	}
	if got, _ := os.ReadFile(briefFile); string(got) != want {
		t.Fatalf("child got brief %q", got)
	}
	if s := d.m.runSummary(); !strings.HasPrefix(s, "review: exit 0, done, STATUS DONE") {
		t.Fatalf("summary %q", s)
	}
	if !strings.Contains(d.view(), "exit 0, done, STATUS DONE") {
		t.Fatalf("output view:\n%s", d.view())
	}

	// The run shows up in History.
	d.keys("esc", "5")
	if v := d.view(); !strings.Contains(v, "1 run") || !strings.Contains(v, "first:unavailable") || !strings.Contains(v, "second") {
		t.Fatalf("history:\n%s", v)
	}
}

func TestRunTabWriteModeAndCancel(t *testing.T) {
	d, _, _ := start(t, "")
	fakeRuns(t, d)
	t.Setenv("FAKE_MODE", "slow")
	d.m.brief = briefValues{task: "t", done: "d", budget: "b", evidence: "e"}
	for i, k := range d.m.kinds {
		if k == "code" {
			d.m.runKindSel = i
		}
	}
	d.keys("4", "enter")
	if d.m.form == nil || !strings.Contains(d.view(), "Run code in write mode?") {
		t.Fatalf("no write-mode question:\n%s", d.view())
	}
	d.keys("enter") // Cancel is the default
	if d.m.run != nil {
		t.Fatal("ran after Cancel")
	}
	d.keys("enter", "y")
	if !d.m.run.running() {
		t.Fatalf("not running; flash %q", d.m.flash)
	}
	d.keys("q")
	if d.quit || !strings.Contains(d.m.flash, "a run is in progress: press q again") {
		t.Fatalf("q during a run: quit %v, flash %q", d.quit, d.m.flash)
	}
	d.keys("c")
	d.waitRun()
	if d.m.run.code != 130 || !strings.Contains(d.m.runSummary(), "exit 130, cancelled") {
		t.Fatalf("cancel: code %d, summary %q\n%s", d.m.run.code, d.m.runSummary(), d.output())
	}
}

func TestCleanLine(t *testing.T) {
	for in, want := range map[string]string{
		"working\r\x1b[32mok\x1b[0m\n": "ok",
		"a\tb\r\n":                     "a    b",
		"\x1b]0;title\x07text":         "text",
		"bell\x07":                     "bell",
	} {
		if got := cleanLine(in); got != want {
			t.Errorf("cleanLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHistoryTab(t *testing.T) {
	d, _, _ := start(t, "")
	p := d.m.project
	os.MkdirAll(filepath.Dir(p.RunsPath()), 0o755)
	os.WriteFile(p.RunsPath(), []byte(`{"time":"2026-12-09T09:00:00","kind":"review","backend":"claude","model":"opus","outcome":"done","status":"DONE","exit":0,"seconds":60,"brief_bytes":111,"prompt_bytes":222,"tokens":{"input":10},"fallbacks":[]}
{"time":"2026-12-10T10:00:00","kind":"code","backend":"codex","model":null,"outcome":"no_status","status":null,"exit":3,"seconds":30,"brief_bytes":333,"prompt_bytes":444,"tokens":{},"fallbacks":["claude:unavailable"]}
{"time":"2026-12-11T11:30:00","kind":"review","backend":"claude","model":"opus","outcome":"done","status":"DONE","exit":0,"seconds":90,"brief_bytes":555,"prompt_bytes":666,"tokens":{"input":20,"output":4},"fallbacks":[]}
`), 0o644)
	var notes strings.Builder
	for i := 1; i <= 7; i++ {
		notes.WriteString("- 2026-12-0" + string(rune('0'+i)) + ": note " + string(rune('0'+i)) + "\n")
	}
	os.WriteFile(p.MemoryPath(), []byte(notes.String()), 0o644)
	d.keys("r", "5")
	v := stripANSI(d.view())
	for _, w := range []string{"3 runs", "1 used a fallback", "claude   review  2     2     2.5      input=30, output=4",
		"12-11 11:30", "no_status", "claude:unavailable", "brief 555 bytes · prompt 666 bytes · input=20, output=4",
		"note 7", "(2 older in"} {
		if !strings.Contains(v, w) {
			t.Fatalf("history lacks %q:\n%s", w, v)
		}
	}
	if strings.Contains(v, "note 2\n") {
		t.Fatalf("shows too many notes:\n%s", v)
	}
	if strings.Index(v, "12-11 11:30") > strings.Index(v, "12-09 09:00") {
		t.Fatalf("not newest first:\n%s", v)
	}
	d.keys("down")
	if !strings.Contains(stripANSI(d.view()), "brief 333 bytes · prompt 444 bytes") {
		t.Fatalf("selection detail:\n%s", d.view())
	}

	d.keys("n")
	d.typeText("use pnpm, not npm")
	d.keys("enter")
	mem, _ := os.ReadFile(p.MemoryPath())
	if !strings.HasSuffix(string(mem), ": use pnpm, not npm\n") || d.m.flash != "noted" {
		t.Fatalf("note: flash %q, memory.md:\n%s", d.m.flash, mem)
	}
	if !strings.Contains(d.view(), "use pnpm, not npm") {
		t.Fatalf("new note not shown:\n%s", d.view())
	}
}
