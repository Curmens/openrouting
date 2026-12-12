package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openrouting/internal/config"
	"openrouting/internal/ojson"
)

func TestParseOutputUsageRegex(t *testing.T) {
	backend := ojson.NewObject()
	backend.Set("usage_regex", `tokens used:?\s*([0-9][0-9,]*)`)
	for name, stderr := range map[string]string{
		"colored": "\x1b[1mtokens used\x1b[0m\n\x1b[2m6,294\x1b[0m\n",
		"plain":   "tokens used\n6,294\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, tokens, _ := ParseOutput(backend, "", stderr)
			if got := tokens.Val("total"); got != int64(6294) {
				t.Fatalf("total = %v, want 6294", got)
			}
		})
	}
}

func TestOpencodeAuthErrorIsLimit(t *testing.T) {
	o := config.Defaults().Obj("backends").Obj("opencode")
	if got := limitHit(o, "Error: Incorrect API key provided."); got != "incorrect api key" {
		t.Fatalf("got %q", got)
	}
}

func TestClaudeSubscriptionLimitsAreLimits(t *testing.T) {
	c := config.Defaults().Obj("backends").Obj("claude")
	for _, msg := range []string{
		"You've hit your session limit · resets 4pm",
		"You've hit your weekly limit · resets Dec 15",
		"You're out of extra usage · resets 4pm",
	} {
		if limitHit(c, msg) == "" {
			t.Fatalf("not a limit: %q", msg)
		}
	}
}

func TestExpandHome(t *testing.T) {
	home, _ := os.UserHomeDir()
	for in, want := range map[string]string{"~": home, "~/.x": home + "/.x", "a~b": "a~b", "~user": "~user"} {
		if got := ExpandHome(in); got != want {
			t.Fatalf("ExpandHome(%q) = %q, want %q", in, got, want)
		}
	}
}

func fakeArgv(t *testing.T, mode string) []string {
	p, err := filepath.Abs(filepath.Join("..", "..", "tests", "fake_backend.py"))
	if err != nil {
		t.Fatal(err)
	}
	py := "python"
	if _, err := exec.LookPath(py); err != nil {
		py = "python3"
	}
	return []string{py, p, mode}
}

func TestExitCodeMapping(t *testing.T) {
	m9, five := -9, 5
	if ExitCodeOf(&m9) != 137 || ExitCodeOf(&five) != 5 || ExitCodeOf(nil) != 1 {
		t.Fatal("bad mapping")
	}
}

func TestLeftoverGrandchildIsKilled(t *testing.T) {
	work := t.TempDir()
	marker := filepath.Join(work, "survived.txt")
	env := append(os.Environ(), "FAKE_MARKER="+marker)
	rc, out, _, _, err := execute(fakeArgv(t, "leftover"), nil, work, 30, env, false)
	if err != nil || rc != 0 || !strings.Contains(out, "STATUS: DONE") {
		t.Fatalf("rc %d err %v\n%s", rc, err, out)
	}
	time.Sleep(4500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a process the backend started outlived the run")
	}
}

func TestDoneCaptured(t *testing.T) {
	work := t.TempDir()
	brief := "Task: x\nDone when: y\nBudget: 1\nEvidence required: z\n"
	rc, out, _, timedOut, err := execute(fakeArgv(t, "done"), &brief, work, 30, os.Environ(), false)
	if err != nil || rc != 0 || timedOut || !strings.Contains(out, "BLOCKERS: none") {
		t.Fatalf("rc %d err %v\n%s", rc, err, out)
	}
}

func TestFingerprintSeesUntrackedEdits(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	work := t.TempDir()
	if err := exec.Command("git", "-C", work, "init", "-q").Run(); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(work, "notes.txt")
	os.WriteFile(notes, []byte("one"), 0o644)
	before, ok := WorktreeFingerprint(work)
	if !ok {
		t.Fatal("no fingerprint")
	}
	if again, _ := WorktreeFingerprint(work); again != before {
		t.Fatal("unstable fingerprint")
	}
	os.WriteFile(notes, []byte("two"), 0o644)
	if after, _ := WorktreeFingerprint(work); after == before {
		t.Fatal("edit not seen")
	}
}
