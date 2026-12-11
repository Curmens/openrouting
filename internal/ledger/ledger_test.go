package ledger

import (
	"os"
	"path/filepath"
	"testing"

	"openrouting/internal/ojson"
)

func TestLoadAndSummarize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "runs.jsonl")
	os.WriteFile(path, []byte(`{"kind":"review","backend":"codex","status":"DONE","seconds":30,"tokens":{"input":100,"cost_usd":0.004},"fallbacks":["claude:unavailable"]}
not json
[1, 2]
{"kind":"code","backend":"claude","status":"BLOCKED","seconds":90,"tokens":{},"fallbacks":[]}
{"kind":"review","backend":"codex","status":"DONE","seconds":15.5,"tokens":{"input":50,"output":7,"cost_usd":0.003},"fallbacks":[]}
`), 0o644)
	runs := Load([]string{path, filepath.Join(dir, "missing.jsonl")})
	if len(runs) != 3 {
		t.Fatalf("loaded %d runs, want 3", len(runs))
	}
	groups, fallbacks := Summarize(runs)
	if fallbacks != 1 || len(groups) != 2 {
		t.Fatalf("fallbacks %d, groups %d", fallbacks, len(groups))
	}
	c, x := groups[0], groups[1]
	if ojson.Str(c.Backend) != "claude" || c.Runs != 1 || c.Done != 0 || c.Seconds != 90 || c.TokenText() != "" {
		t.Fatalf("claude group: %+v", c)
	}
	if ojson.Str(x.Backend) != "codex" || ojson.Str(x.Kind) != "review" || x.Runs != 2 || x.Done != 2 || x.Seconds != 45.5 {
		t.Fatalf("codex group: %+v", x)
	}
	if got := x.TokenText(); got != "input=150, cost_usd=0.01, output=7" {
		t.Fatalf("tokens %q", got)
	}
}
