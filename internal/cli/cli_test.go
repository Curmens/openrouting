package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openrouting/internal/brief"
	"openrouting/internal/config"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
	"openrouting/internal/runner"
)

const goodBrief = "Task: add a flag\nDone when: tests pass\nBudget: 3 attempts\nEvidence required: test output\n"

func fakePath(t *testing.T) string {
	p, err := filepath.Abs(filepath.Join("..", "..", "tests", "fake_backend.py"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func python() string {
	if which("python") != "" {
		return "python"
	}
	return "python3"
}

func fakeBackend(t *testing.T, mode, output string) map[string]any {
	if output == "" {
		output = "text"
	}
	return map[string]any{
		"command":        []any{python(), fakePath(t), mode, "{model_args}", "{mode_args}"},
		"model_args":     []any{"--model", "{model}"},
		"modes":          map[string]any{"read": []any{"ro"}, "write": []any{"rw"}},
		"prompt_via":     "stdin",
		"output":         output,
		"usage_regex":    "tokens used:?\\s*([0-9][0-9,]*)",
		"limit_patterns": []any{"usage limit"},
	}
}

type env struct {
	t    *testing.T
	home string
	work string
}

func setup(t *testing.T) *env {
	tmp := t.TempDir()
	e := &env{t: t, home: filepath.Join(tmp, "home"), work: filepath.Join(tmp, "work")}
	if err := os.MkdirAll(e.work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENROUTING_HOME", e.home)
	t.Setenv("OPENROUTING_PROJECT", "")
	os.Unsetenv("OPENROUTING_PROJECT")
	t.Setenv(runner.DepthEnv, "")
	os.Unsetenv(runner.DepthEnv)
	return e
}

func (e *env) writeGlobal(data any) {
	if err := os.MkdirAll(e.home, 0o755); err != nil {
		e.t.Fatal(err)
	}
	b, _ := json.Marshal(data)
	if err := os.WriteFile(config.GlobalPath(), b, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// setupBackends writes a config whose "code" kind routes through names in order.
func (e *env) setupBackends(names []string, backends map[string]any) {
	var route []any
	for _, n := range names {
		route = append(route, map[string]any{"backend": n})
	}
	e.writeGlobal(map[string]any{
		"backends": backends,
		"kinds":    map[string]any{"code": map[string]any{"mode": "write", "route": route, "graph": false}},
	})
}

// cli runs openroute -C work argv..., feeding stdin (nil: a terminal-like empty stdin).
func (e *env) cli(stdin *string, argv ...string) (int, string, string) {
	return e.cliRaw(stdin, append([]string{"-C", e.work}, argv...)...)
}

// cliRaw runs openroute argv... without adding -C.
func (e *env) cliRaw(stdin *string, argv ...string) (int, string, string) {
	dir := e.t.TempDir()
	outF, _ := os.Create(filepath.Join(dir, "out"))
	errF, _ := os.Create(filepath.Join(dir, "err"))
	inPath := filepath.Join(dir, "in")
	text := ""
	if stdin != nil {
		text = *stdin
	}
	os.WriteFile(inPath, []byte(text), 0o644)
	inF, _ := os.Open(inPath)
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outF, errF
	Stdout, Stderr, Stdin = outF, errF, inF
	code := Main(argv)
	os.Stdout, os.Stderr = oldOut, oldErr
	Stdout, Stderr, Stdin = os.Stdout, os.Stderr, os.Stdin
	outF.Close()
	errF.Close()
	inF.Close()
	o, _ := os.ReadFile(filepath.Join(dir, "out"))
	er, _ := os.ReadFile(filepath.Join(dir, "err"))
	return code, string(o), string(er)
}

func (e *env) lastRun() map[string]any {
	p, err := projects.Resolve(e.work, false)
	if err != nil {
		e.t.Fatal(err)
	}
	data, err := os.ReadFile(p.RunsPath())
	if err != nil {
		e.t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func str(s string) *string { return &s }

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }

// ------------------------------------------------------------------ brief

func TestBriefMissingFields(t *testing.T) {
	_, err := brief.Check("Task: x\n", 10000, 6000)
	if err == nil || !strings.Contains(err.Error(), "Done when:") {
		t.Fatalf("got %v", err)
	}
}

func TestBriefSizeLimits(t *testing.T) {
	warns, err := brief.Check(goodBrief+"Context: "+strings.Repeat("x", 7000), 10000, 6000)
	if err != nil || len(warns) == 0 {
		t.Fatalf("warns=%v err=%v", warns, err)
	}
	if _, err := brief.Check(goodBrief+strings.Repeat("x", 11000), 10000, 6000); err == nil {
		t.Fatal("oversized brief accepted")
	}
}

func TestBriefReadModeRuleAndOrder(t *testing.T) {
	p := brief.Assemble(goodBrief, "read", "## Project knowledge: a\nK", "## Code graph\nG", "")
	if !strings.Contains(p, "read-only run") {
		t.Fatal("no read rule")
	}
	if !(strings.Index(p, "Project knowledge") < strings.Index(p, "## Brief") && strings.Index(p, "## Brief") < strings.Index(p, "## Code graph")) {
		t.Fatal("wrong order")
	}
	if strings.Contains(brief.Assemble(goodBrief, "write", "", "", ""), "read-only run") {
		t.Fatal("read rule in write mode")
	}
}

func TestBriefNoAttributionRule(t *testing.T) {
	for _, mode := range []string{"read", "write"} {
		if !strings.Contains(brief.Assemble(goodBrief, mode, "", "", ""), "No attribution") {
			t.Fatalf("no attribution rule in %s mode", mode)
		}
	}
}

func TestBriefContextRules(t *testing.T) {
	small := brief.Assemble(goodBrief, "write", "", "", "")
	if !strings.Contains(small, brief.ContextRuleSmall) {
		t.Fatal("default prompt lacks small context rule")
	}
	if !strings.Contains(small, "broadly.\n"+brief.ContextRuleSmall+"\n- Keep command output short") {
		t.Fatal("context rule is not a bullet in the rules list")
	}
	large := brief.Assemble(goodBrief, "write", "", "", "large")
	if !strings.Contains(large, brief.ContextRuleLarge) || strings.Contains(large, brief.ContextRuleSmall) {
		t.Fatal("large prompt has incorrect context rule")
	}
}

func TestValidatePromptContext(t *testing.T) {
	cfg := config.Defaults()
	cfg.Obj("prompt").Set("context", "huge")
	if err := config.Validate(cfg); err == nil || err.Error() != "prompt.context must be small or large" {
		t.Fatalf("invalid context error = %v", err)
	}
	cfg.Obj("prompt").Set("context", "large")
	if err := config.Validate(cfg); err != nil {
		t.Fatalf("large context rejected: %v", err)
	}
}

func TestBriefStatus(t *testing.T) {
	if s := brief.StatusOf("x\n**STATUS:** done"); s != "DONE" {
		t.Fatalf("got %q", s)
	}
	if s := brief.StatusOf("the status is fine"); s != "" {
		t.Fatalf("got %q", s)
	}
}

// ------------------------------------------------------------------ projects

func TestRemoteNormalization(t *testing.T) {
	for _, u := range []string{"git@github.com:Me/App.git", "https://github.com/me/app", "ssh://git@github.com:22/me/app.git"} {
		if got := projects.NormalizeRemote(u); got != "github.com/me/app" {
			t.Errorf("%s -> %s", u, got)
		}
	}
}

func TestPathProjectsAreSeparate(t *testing.T) {
	e := setup(t)
	other := filepath.Join(filepath.Dir(e.work), "other")
	os.MkdirAll(other, 0o755)
	a, _ := projects.Resolve(e.work, true)
	b, _ := projects.Resolve(other, true)
	if a.ID == b.ID {
		t.Fatal("same id")
	}
	if _, err := projects.Remember(a, "uses tabs"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(projects.KnowledgeBlock(a, 2500, 15), "uses tabs") {
		t.Fatal("note missing")
	}
	if projects.KnowledgeBlock(b, 2500, 15) != "" {
		t.Fatal("knowledge leaked")
	}
}

func TestForcedProject(t *testing.T) {
	e := setup(t)
	t.Setenv("OPENROUTING_PROJECT", "My Thing")
	p, _ := projects.Resolve(e.work, true)
	if p.ID != "my-thing" {
		t.Fatalf("got %s", p.ID)
	}
}

func TestTemplateIsEmptyKnowledge(t *testing.T) {
	e := setup(t)
	p, _ := projects.Resolve(e.work, true)
	if projects.KnowledgeBlock(p, 2500, 15) != "" {
		t.Fatal("template counted as knowledge")
	}
	os.WriteFile(p.KnowledgePath(), []byte("# T\n\n## Stack\nPython 3.12\n\n## Pitfalls\n"), 0o644)
	block := projects.KnowledgeBlock(p, 2500, 15)
	if !strings.Contains(block, "## Stack\nPython 3.12") || strings.Contains(block, "Pitfalls") {
		t.Fatalf("block: %q", block)
	}
}

func TestKnowledgeTrimmed(t *testing.T) {
	e := setup(t)
	p, _ := projects.Resolve(e.work, true)
	var lines []string
	for i := 0; i < 200; i++ {
		lines = append(lines, "line "+jsonOf(i)+" "+strings.Repeat("y", 50))
	}
	os.WriteFile(p.KnowledgePath(), []byte("## Stack\n"+strings.Join(lines, "\n")), 0o644)
	block := projects.KnowledgeBlock(p, 1000, 15)
	if len(block) > 1000 || !strings.Contains(block, "trimmed") {
		t.Fatalf("len %d", len(block))
	}
}

// ------------------------------------------------------------------ config

func TestConfigMergeAndValidate(t *testing.T) {
	e := setup(t)
	e.writeGlobal(map[string]any{"$comment": "x", "limits": map[string]any{"ttl_seconds": 5}})
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	lim := cfg.Obj("limits")
	if intOf(lim.Val("ttl_seconds")) != 5 || intOf(lim.Val("max_brief_bytes")) != 10000 {
		t.Fatal(ojson.Marshal(lim))
	}
	e.writeGlobal(map[string]any{"kinds": map[string]any{"code": map[string]any{"route": []any{map[string]any{"backend": "nope"}}}}})
	if _, err := config.Load(""); err == nil {
		t.Fatal("bad backend accepted")
	}
}

func TestProjectOverride(t *testing.T) {
	e := setup(t)
	p, _ := projects.Resolve(e.work, true)
	os.WriteFile(p.ConfigPath(), []byte(`{"limits": {"knowledge_bytes": 99}}`), 0o644)
	cfg, err := config.Load(p.ConfigPath())
	if err != nil || intOf(cfg.Obj("limits").Val("knowledge_bytes")) != 99 {
		t.Fatal(err)
	}
}

func TestBuildCommand(t *testing.T) {
	e := setup(t)
	b := config.Defaults().Obj("backends")
	argv, stdin := runner.BuildCommand(b.Obj("codex"), "", "read", "P", e.work, "")
	want := []string{"codex", "exec", "--skip-git-repo-check", "--sandbox", "read-only", "-"}
	if jsonOf(argv) != jsonOf(want) || stdin == nil || *stdin != "P" {
		t.Fatalf("argv %v", argv)
	}
	argv, stdin = runner.BuildCommand(b.Obj("opencode"), "m1", "write", "P", e.work, "")
	if argv[len(argv)-1] != "P" || !strings.Contains(jsonOf(argv), `"m1"`) || stdin != nil {
		t.Fatalf("argv %v", argv)
	}
	// A named agent replaces the mode's agent.
	argv, _ = runner.BuildCommand(b.Obj("opencode"), "", "read", "P", e.work, "review")
	if !strings.Contains(jsonOf(argv), `"--agent","review"`) || strings.Contains(jsonOf(argv), `"plan"`) {
		t.Fatalf("argv %v", argv)
	}
}

func TestRouteStepAgentAndEnvValidated(t *testing.T) {
	e := setup(t)
	e.writeGlobal(map[string]any{"kinds": map[string]any{"review": map[string]any{"route": []any{
		map[string]any{"backend": "opencode", "agent": "review", "env": map[string]any{"X": "1"}}}}}})
	if _, err := config.Load(""); err != nil {
		t.Fatal(err)
	}
	if code, out, errS := e.cli(nil, "kinds"); code != 0 || !strings.Contains(out, "opencode(agent review)") {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
	for _, step := range []map[string]any{
		{"backend": "codex", "agent": "review"}, // codex has no agent_args
		{"backend": "opencode", "agent": ""},
		{"backend": "opencode", "env": "X=1"},
	} {
		e.writeGlobal(map[string]any{"kinds": map[string]any{"review": map[string]any{"route": []any{step}}}})
		if _, err := config.Load(""); err == nil {
			t.Fatalf("accepted %v", step)
		}
	}
}

func TestBackendExtends(t *testing.T) {
	e := setup(t)
	e.writeGlobal(map[string]any{
		"backends": map[string]any{"claude-work": map[string]any{
			"extends": "claude", "env": map[string]any{"CLAUDE_CONFIG_DIR": "~/.claude-work"}}},
		"kinds": map[string]any{"review": map[string]any{"route": []any{
			map[string]any{"backend": "claude", "model": "opus"},
			map[string]any{"backend": "claude-work", "model": "opus"}}}},
	})
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	work, base := cfg.Obj("backends").Obj("claude-work"), cfg.Obj("backends").Obj("claude")
	if jsonOf(work.Val("command")) != jsonOf(base.Val("command")) ||
		jsonOf(work.Val("limit_patterns")) != jsonOf(base.Val("limit_patterns")) ||
		work.Obj("env").Str("CLAUDE_CONFIG_DIR") != "~/.claude-work" {
		t.Fatalf("claude-work not built from claude: %v", work.Keys())
	}
	if code, out, errS := e.cli(nil, "kinds"); code != 0 || !strings.Contains(out, "claude(opus) -> claude-work(opus)") {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
	for _, c := range []struct {
		backends map[string]any
		msg      string
	}{
		{map[string]any{"x": map[string]any{"extends": "nope"}}, "backend 'x': extends unknown backend 'nope'"},
		{map[string]any{"x": map[string]any{"extends": "y"}, "y": map[string]any{"extends": "x"}}, "backend 'x': extends loop (x -> y -> x)"},
		{map[string]any{"x": map[string]any{"extends": 5}}, "backend 'x': extends must be a backend name"},
	} {
		e.writeGlobal(map[string]any{"backends": c.backends})
		if _, err := config.Load(""); err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Fatalf("want %q, got %v", c.msg, err)
		}
	}
}

// ------------------------------------------------------------------ run

func TestRunDone(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "done", "")})
	code, out, errS := e.cli(str(goodBrief), "run", "code")
	if code != 0 || !strings.Contains(out, "STATUS: DONE") {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
	r := e.lastRun()
	if r["backend"] != "a" || r["status"] != "DONE" || jsonOf(r["tokens"]) != `{"total":1234}` {
		t.Fatal(jsonOf(r))
	}
}

func TestFallbackOnLimitAndMissing(t *testing.T) {
	e := setup(t)
	missing := fakeBackend(t, "done", "")
	missing["command"] = []any{"definitely-not-a-real-binary-xyz"}
	e.setupBackends([]string{"gone", "limited", "b"}, map[string]any{
		"gone": missing, "limited": fakeBackend(t, "limit", ""), "b": fakeBackend(t, "done", "")})
	code, _, errS := e.cli(str(goodBrief), "run", "code")
	if code != 0 || !strings.Contains(errS, "falling back") {
		t.Fatalf("code %d\n%s", code, errS)
	}
	if f := jsonOf(e.lastRun()["fallbacks"]); f != `["gone:missing","limited:unavailable"]` {
		t.Fatal(f)
	}
}

func TestClaudeAuthFailureFallsBack(t *testing.T) {
	e := setup(t)
	auth := fakeBackend(t, "authfail", "claude-json")
	var pats []any
	for _, p := range config.Defaults().Obj("backends").Obj("claude").List("limit_patterns") {
		pats = append(pats, ojson.Str(p))
	}
	auth["limit_patterns"] = pats
	e.setupBackends([]string{"c", "b"}, map[string]any{"c": auth, "b": fakeBackend(t, "done", "")})
	code, _, errS := e.cli(str(goodBrief), "run", "code")
	if code != 0 {
		t.Fatalf("code %d\n%s", code, errS)
	}
	if f := jsonOf(e.lastRun()["fallbacks"]); f != `["c:unavailable"]` {
		t.Fatal(f)
	}
}

func TestAllUnavailable(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"limited"}, map[string]any{"limited": fakeBackend(t, "limit", "")})
	if code, _, _ := e.cli(str(goodBrief), "run", "code"); code != runner.ExitAllUnavailable {
		t.Fatalf("code %d", code)
	}
}

func TestNoStatusDoesNotFallBack(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a", "b"}, map[string]any{"a": fakeBackend(t, "nostatus", ""), "b": fakeBackend(t, "done", "")})
	code, _, errS := e.cli(str(goodBrief), "run", "code")
	if code != runner.ExitNoStatus || strings.Contains(errS, "falling back") {
		t.Fatalf("code %d\n%s", code, errS)
	}
}

func TestTimeout(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "sleep", "")})
	if code, _, _ := e.cli(str(goodBrief), "run", "code", "--ttl", "2"); code != runner.ExitTimeout {
		t.Fatalf("code %d", code)
	}
}

func TestTTLCoversPromptHandover(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "noread", "")})
	big := goodBrief + "Context: " + strings.Repeat("x", 9000) + "\n"
	start := time.Now()
	if code, _, _ := e.cli(&big, "run", "code", "--ttl", "2"); code != runner.ExitTimeout {
		t.Fatalf("code %d", code)
	}
	if time.Since(start) > 20*time.Second {
		t.Fatal("too slow")
	}
}

func TestLeftoverChildKeepsLastLine(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "orphan", "")})
	start := time.Now()
	code, out, errS := e.cli(str(goodBrief), "run", "code")
	if code != 0 || !strings.Contains(out, "STATUS: DONE") {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
	if d := time.Since(start); d > 5500*time.Millisecond {
		t.Fatalf("took %s", d)
	}
}

func TestNonObjectJSONIsNoStatus(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "jsonlist", "claude-json")})
	if code, _, _ := e.cli(str(goodBrief), "run", "code"); code != runner.ExitNoStatus {
		t.Fatalf("code %d", code)
	}
}

func TestLimitWordInLongReplyDoesNotFallBack(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a", "b"}, map[string]any{"a": fakeBackend(t, "longmention", ""), "b": fakeBackend(t, "done", "")})
	code, _, errS := e.cli(str(goodBrief), "run", "code")
	if code != runner.ExitNoStatus || strings.Contains(errS, "falling back") {
		t.Fatalf("code %d\n%s", code, errS)
	}
}

func TestBadDepthValueIsRefused(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "done", "")})
	t.Setenv(runner.DepthEnv, "abc")
	if code, _, _ := e.cli(str(goodBrief), "run", "code"); code != runner.ExitUsage {
		t.Fatalf("code %d", code)
	}
}

func TestDepthGuard(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "done", "")})
	t.Setenv(runner.DepthEnv, "1")
	if code, _, _ := e.cli(str(goodBrief), "run", "code"); code != runner.ExitUsage {
		t.Fatalf("code %d", code)
	}
}

func TestBatchLauncherWithPromptArgFallsBack(t *testing.T) {
	if os.PathSeparator != '\\' {
		t.Skip("batch launchers are Windows-only")
	}
	e := setup(t)
	cmd := filepath.Join(e.work, "agent.cmd")
	os.WriteFile(cmd, []byte("@echo STATUS: DONE\r\n"), 0o644)
	launcher := map[string]any{"command": []any{cmd, "{prompt}"}, "prompt_via": "arg", "output": "text"}
	e.setupBackends([]string{"bat", "b"}, map[string]any{"bat": launcher, "b": fakeBackend(t, "done", "")})
	code, _, errS := e.cli(str(goodBrief), "run", "code")
	if code != 0 || !strings.Contains(errS, "batch launcher") {
		t.Fatalf("code %d\n%s", code, errS)
	}
}

func TestClaudeJSONOutput(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "json", "claude-json")})
	code, out, errS := e.cli(str(goodBrief), "run", "code")
	if code != 0 || !strings.Contains(out, "**STATUS:** DONE") {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
	if tok := jsonOf(e.lastRun()["tokens"]); tok != `{"cost_usd":0.01,"input":10,"output":5}` {
		t.Fatal(tok)
	}
}

func TestModelAndModeArgs(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "echo-args", "")})
	code, out, errS := e.cli(str(goodBrief), "run", "code", "--model", "big")
	if code != 0 || !strings.Contains(out, `["--model", "big", "rw"]`) {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
}

func TestRouteStepAgentAndEnv(t *testing.T) {
	e := setup(t)
	b := fakeBackend(t, "echo-args", "")
	b["agent_args"] = []any{"agent", "{agent}"}
	b["env"] = map[string]any{"OR_TEST_BASE": "b", "OR_TEST_SHARED": "backend"}
	e.writeGlobal(map[string]any{
		"backends": map[string]any{"a": b},
		"kinds": map[string]any{"code": map[string]any{"mode": "write", "graph": false, "route": []any{
			map[string]any{"backend": "a", "agent": "reviewer", "env": map[string]any{"OR_TEST_SHARED": "step"}}}}},
	})
	code, out, errS := e.cli(str(goodBrief), "run", "code")
	if code != 0 || !strings.Contains(out, `["agent", "reviewer"]`) ||
		!strings.Contains(out, `ENV {"OR_TEST_BASE": "b", "OR_TEST_SHARED": "step"}`) ||
		!strings.Contains(errS, "a (agent reviewer) [write]") {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
	// --backend keeps the agent and env of the kind's own step for that backend.
	code, out, errS = e.cli(str(goodBrief), "run", "code", "--backend", "a", "--model", "m")
	if code != 0 || !strings.Contains(out, `["--model", "m", "agent", "reviewer"]`) ||
		!strings.Contains(out, `"OR_TEST_SHARED": "step"`) {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
}

func TestFallsBackToSecondAccount(t *testing.T) {
	e := setup(t)
	e.writeGlobal(map[string]any{
		"backends": map[string]any{
			"acct-a": fakeBackend(t, "limit", ""),
			"acct-b": map[string]any{
				"extends": "acct-a",
				"command": []any{python(), fakePath(t), "echo-args", "{model_args}", "{mode_args}"},
				"env":     map[string]any{"OR_TEST_DIR": "~/.acct-b", "OR_TEST_PLAIN": "a~b"},
			},
		},
		"kinds": map[string]any{"code": map[string]any{"mode": "write", "graph": false, "route": []any{
			map[string]any{"backend": "acct-a"}, map[string]any{"backend": "acct-b"}}}},
	})
	home, _ := os.UserHomeDir()
	code, out, errS := e.cli(str(goodBrief), "run", "code")
	if code != 0 || !strings.Contains(errS, "acct-a unavailable") ||
		!strings.Contains(out, `ENV {"OR_TEST_DIR": "`+home+`/.acct-b", "OR_TEST_PLAIN": "a~b"}`) {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
	if code, out, errS := e.cli(nil, "stats"); code != 0 || !strings.Contains(out, "acct-b") {
		t.Fatalf("code %d\n%s\n%s", code, out, errS)
	}
}

func TestBadBriefRefused(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "done", "")})
	code, _, errS := e.cli(str("Task: only this"), "run", "code")
	if code != runner.ExitUsage || !strings.Contains(errS, "missing") {
		t.Fatalf("code %d\n%s", code, errS)
	}
}

func TestDryRunIncludesKnowledge(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "done", "")})
	e.cli(nil, "remember", "run make check before pushing")
	code, out, _ := e.cli(str(goodBrief), "run", "code", "--dry-run")
	if code != 0 || !strings.Contains(out, "run make check before pushing") || !strings.Contains(out, "## Brief") {
		t.Fatalf("code %d\n%s", code, out)
	}
	_, out, _ = e.cli(str(goodBrief), "run", "code", "--dry-run", "--no-knowledge")
	if strings.Contains(out, "make check") {
		t.Fatal("knowledge not dropped")
	}
}

// ------------------------------------------------------------------ cli

func TestMiscCommands(t *testing.T) {
	e := setup(t)
	for _, argv := range [][]string{{"init"}, {"kinds"}, {"config"}, {"project"}, {"project", "list"},
		{"knowledge"}, {"instructions"}, {"stats"}, {"stats", "--all"}} {
		if code, _, errS := e.cli(nil, argv...); code != 0 {
			t.Errorf("%v: code %d %s", argv, code, errS)
		}
	}
	if !exists(config.GlobalPath()) {
		t.Fatal("init wrote no config")
	}
}

func TestUsageErrors(t *testing.T) {
	e := setup(t)
	for _, argv := range [][]string{
		{}, {"nope"}, {"run"}, {"run", "code", "a", "b"}, {"project", "bogus"}, {"run", "code", "--ttl", "x"},
		{"kinds", "--bogus"}, {"kinds", "extra"}, {"remember"}, {"init", "x"},
		{"config", "--def"}, // abbreviated long options are not accepted
	} {
		if code, _, errS := e.cli(nil, argv...); code != 2 || !strings.Contains(errS, "--help' for usage") {
			t.Errorf("%v: code %d\n%s", argv, code, errS)
		}
	}
	if code, out, _ := e.cli(nil, "--version"); code != 0 || strings.TrimSpace(out) != "openroute "+Version {
		t.Fatalf("version: %q", out)
	}
	if code, _, _ := e.cli(nil, "config", "--defaults"); code != 0 {
		t.Fatal("config --defaults failed")
	}
}

func TestHelpAndCompletion(t *testing.T) {
	e := setup(t)
	code, out, errS := e.cli(nil, "--help")
	for _, c := range []string{"init", "doctor", "kinds", "config", "run", "stats", "project", "remember", "knowledge", "instructions", "completion"} {
		if code != 0 || !strings.Contains(out, "  "+c+" ") {
			t.Fatalf("help lacks %q (code %d)\n%s\n%s", c, code, out, errS)
		}
	}
	if code, out, _ := e.cli(nil, "run", "--help"); code != 0 || !strings.Contains(out, "124 time limit") {
		t.Fatalf("run help: code %d\n%s", code, out)
	}
	if code, out, _ := e.cli(nil, "completion", "zsh"); code != 0 || !strings.Contains(out, "#compdef openroute") {
		t.Fatalf("completion: code %d\n%.200s", code, out)
	}
}

func TestFlagsFromEnvironment(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "sleep", "")})
	// OPENROUTE_CWD stands in for -C, and -C may also come after the command.
	t.Setenv("OPENROUTE_CWD", e.work)
	_, want, _ := e.cli(nil, "project", "path")
	if code, out, errS := e.cliRaw(nil, "project", "path"); code != 0 || out != want {
		t.Fatalf("OPENROUTE_CWD: code %d %q want %q\n%s", code, out, want, errS)
	}
	t.Setenv("OPENROUTE_CWD", "")
	if code, out, _ := e.cliRaw(nil, "project", "path", "-C", e.work); code != 0 || out != want {
		t.Fatalf("-C after the command: code %d %q", code, out)
	}
	// OPENROUTE_TTL sets run --ttl; the flag wins; a bad value is a usage error.
	t.Setenv("OPENROUTE_TTL", "2")
	if code, _, _ := e.cli(str(goodBrief), "run", "code"); code != runner.ExitTimeout {
		t.Fatalf("OPENROUTE_TTL: code %d", code)
	}
	t.Setenv("OPENROUTE_TTL", "soon")
	if code, _, errS := e.cli(str(goodBrief), "run", "code"); code != runner.ExitUsage || !strings.Contains(errS, "OPENROUTE_TTL") {
		t.Fatalf("bad OPENROUTE_TTL: code %d\n%s", code, errS)
	}
	if code, _, _ := e.cli(str(goodBrief), "run", "code", "--ttl", "2"); code != runner.ExitTimeout {
		t.Fatalf("--ttl over a bad OPENROUTE_TTL: code %d", code)
	}
}

func TestStatsAfterRuns(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "done", "")})
	e.cli(str(goodBrief), "run", "code")
	e.cli(str(goodBrief), "run", "code")
	code, out, _ := e.cli(nil, "stats")
	if code != 0 || !strings.Contains(out, "2 runs") || !strings.Contains(out, "total=2468") {
		t.Fatalf("code %d\n%s", code, out)
	}
}
