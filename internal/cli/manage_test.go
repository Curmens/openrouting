package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"charm.land/huh/v2"

	"openrouting/internal/config"
	"openrouting/internal/projects"
	"openrouting/internal/runner"
)

var fakeCLIs = map[string]string{
	"claude": `#!/bin/sh
dir="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
case "$1 $2" in
"auth status")
  if [ -f "$dir/in" ]; then echo '{"loggedIn": true, "email": "me@example.com", "subscriptionType": "max"}'; exit 0; fi
  echo '{"loggedIn": false}'; exit 1;;
"auth login") mkdir -p "$dir"; touch "$dir/in"; echo "signed in";;
esac
`,
	"codex":    "#!/bin/sh\necho 'Not logged in'; exit 1\n",
	"opencode": "#!/bin/sh\necho '0 credentials'\n",
}

// isolate puts fake claude/codex/opencode and python first on a minimal PATH, with HOME in a temp folder.
func isolate(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake CLIs are shell scripts")
	}
	py := which(python())
	if py == "" {
		t.Skip("needs python for the fake backend")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	os.MkdirAll(bin, 0o755)
	for name, text := range fakeCLIs {
		os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755)
	}
	os.Symlink(py, filepath.Join(bin, "python"))
	os.Symlink(py, filepath.Join(bin, "python3"))
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	return home
}

func TestAccountCommands(t *testing.T) {
	e := setup(t)
	home := isolate(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "done", ""), "lim": fakeBackend(t, "limit", "")})

	code, out, errS := e.cli(nil, "account", "add", "claude", "claude-2", "--kinds", "code", "--model", "opus")
	if code != 0 || !strings.Contains(out, "code: a -> claude-2:opus") || !strings.Contains(out, "openroute account login claude-2") {
		t.Fatalf("add: %d\n%s\n%s", code, out, errS)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude-2")); err != nil {
		t.Fatal("add did not create the login folder")
	}
	for _, argv := range [][]string{
		{"account", "add", "claude", "claude-2"},
		{"account", "add", "antigravity", "agy-2"},
		{"account", "add", "claude", "c3", "--dir", "~/.claude"},
		{"account", "add", "claude", "c3", "--kinds", "nope"},
		{"account", "add", "claude", "bad name"},
		{"account", "login", "nope"},
		{"account", "test", "nope"},
		{"account", "remove", "claude"},
		{"account", "remove", "claude-2", "--project"},
	} {
		if code, _, errS := e.cli(nil, argv...); code != 2 {
			t.Errorf("%v: code %d\n%s", argv, code, errS)
		}
	}
	if _, _, errS := e.cli(nil, "account", "add", "antigravity", "agy-2"); !strings.Contains(errS, "OS keyring") {
		t.Errorf("antigravity refusal should say why: %s", errS)
	}

	code, out, _ = e.cli(nil, "account", "list", "--json")
	var rows []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &rows) != nil {
		t.Fatalf("list --json: %d %s", code, out)
	}
	byName := map[string]map[string]any{}
	for _, r := range rows {
		byName[r["name"].(string)] = r
	}
	if r := byName["claude-2"]; r["status"] != "not signed in" || r["in"] != "global" || r["login"] != "~/.claude-2" || jsonOf(r["kinds"]) != `["code"]` {
		t.Fatalf("claude-2 row: %v", r)
	}
	if r := byName["a"]; r["cli"] != nil || r["status"] != "unknown" {
		t.Fatalf("a row: %v", r)
	}

	code, out, errS = e.cli(nil, "account", "login", "claude-2")
	if code != 0 || !strings.Contains(out, "claude-2: signed in (me@example.com, max)") {
		t.Fatalf("login: %d\n%s\n%s", code, out, errS)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "in")); err == nil {
		t.Fatal("login signed in the default account")
	}
	if code, out, _ := e.cli(nil, "account", "list"); code != 0 || !strings.Contains(out, "signed in (me@example.com, max)") || !strings.Contains(out, "NAME") {
		t.Fatalf("list: %d\n%s", code, out)
	}

	code, out, _ = e.cli(nil, "account", "test", "a", "--json")
	var res map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || res["outcome"] != "done" || res["status"] != "DONE" {
		t.Fatalf("test --json: %d %q", code, out)
	}
	if code, out, _ := e.cli(nil, "account", "test", "lim"); code != 4 || !strings.Contains(out, "lim: unavailable") {
		t.Fatalf("test lim: %d %s", code, out)
	}

	code, out, _ = e.cli(nil, "account", "remove", "claude-2")
	if code != 0 || !strings.Contains(out, "code: a\n") || !strings.Contains(out, "~/.claude-2 was left as it is") {
		t.Fatalf("remove: %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude-2", "in")); err != nil {
		t.Fatal("remove deleted the login")
	}
}

func TestAccountAddAsksWhereToSave(t *testing.T) {
	e := setup(t)
	isolate(t)
	e.setupBackends([]string{"a"}, map[string]any{"a": fakeBackend(t, "done", "")})

	oldTerm, oldAsk := isTerminal, askScope
	t.Cleanup(func() { isTerminal, askScope = oldTerm, oldAsk })
	isTerminal = func() bool { return true }
	var answer bool
	var answerErr error
	asked := 0
	askScope = func(cwd, name string) (bool, error) {
		asked++
		return answer, answerErr
	}
	in := func(name string) any {
		t.Helper()
		_, out, _ := e.cli(nil, "account", "list", "--no-status", "--json")
		var rows []map[string]any
		json.Unmarshal([]byte(out), &rows)
		for _, r := range rows {
			if r["name"] == name {
				return r["in"]
			}
		}
		return nil
	}

	answer = true
	if code, out, errS := e.cli(nil, "account", "add", "claude", "proj-acct"); code != 0 || asked != 1 || in("proj-acct") != "project" {
		t.Fatalf("answered project: code %d, asked %d, in %v\n%s\n%s", code, asked, in("proj-acct"), out, errS)
	}

	answer, answerErr = false, huh.ErrUserAborted
	if code, out, _ := e.cli(nil, "account", "add", "claude", "gone"); code != runner.ExitInterrupted || !strings.Contains(out, "nothing saved") || in("gone") != nil {
		t.Fatalf("aborted: code %d, in %v\n%s", code, in("gone"), out)
	}

	answerErr = nil
	asked = 0
	if code, _, errS := e.cli(nil, "account", "add", "claude", "glob", "--global"); code != 0 || asked != 0 || in("glob") != "global" {
		t.Fatalf("--global: code %d, asked %d, in %v\n%s", code, asked, in("glob"), errS)
	}
	if code, _, errS := e.cli(nil, "account", "add", "claude", "both", "--global", "--project"); code != 2 || asked != 0 {
		t.Fatalf("--global --project: code %d, asked %d\n%s", code, asked, errS)
	}

	isTerminal = func() bool { return false }
	if code, _, _ := e.cli(nil, "account", "add", "claude", "script"); code != 0 || asked != 0 || in("script") != "global" {
		t.Fatalf("no terminal: code %d, asked %d, in %v", code, asked, in("script"))
	}
}

func TestRouteCommands(t *testing.T) {
	e := setup(t)
	e.setupBackends([]string{"a", "b"}, map[string]any{
		"a": fakeBackend(t, "done", ""), "b": fakeBackend(t, "done", ""), "c": fakeBackend(t, "done", "")})
	show := func() string {
		_, out, _ := e.cli(nil, "route", "show", "code")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		return strings.Join(strings.Fields(lines[len(lines)-1]), " ")
	}
	steps := []struct {
		argv []string
		want string
	}{
		{[]string{"route", "add", "code", "c", "--at", "1"}, "code write global c -> a -> b"},
		{[]string{"route", "move", "code", "c", "3"}, "code write global a -> b -> c"},
		{[]string{"route", "remove", "code", "b"}, "code write global a -> c"},
		{[]string{"route", "set", "code", "b:m1", "a", "--project"}, "code write project b:m1 -> a"},
		{[]string{"route", "add", "code", "c", "--project"}, "code write project b:m1 -> a -> c"},
		{[]string{"route", "reset", "code", "--project"}, "code write global a -> c"},
	}
	for _, s := range steps {
		if code, out, errS := e.cli(nil, s.argv...); code != 0 {
			t.Fatalf("%v: %d\n%s%s", s.argv, code, out, errS)
		}
		if got := show(); got != s.want {
			t.Fatalf("after %v: %q, want %q", s.argv, got, s.want)
		}
	}
	before, _ := os.ReadFile(config.GlobalPath())
	for _, argv := range [][]string{
		{"route", "set", "code", "nope"},
		{"route", "set", "nokind", "a"},
		{"route", "set", "code", "a:"},
		{"route", "move", "code", "a", "9"},
		{"route", "remove", "code", "zzz"},
		{"route", "remove", "code", "a"}, // would leave only c: fine, so check the last step below
		{"route", "reset", "code", "--project"},
		{"route", "show", "nokind"},
	} {
		code, _, errS := e.cli(nil, argv...)
		if argv[1] == "remove" && argv[3] == "a" {
			if code != 0 {
				t.Fatalf("%v: %d %s", argv, code, errS)
			}
			before, _ = os.ReadFile(config.GlobalPath())
			continue
		}
		if code != 2 {
			t.Errorf("%v: code %d\n%s", argv, code, errS)
		}
	}
	if code, _, errS := e.cli(nil, "route", "remove", "code", "c"); code != 2 || !strings.Contains(errS, "at least one route step") {
		t.Fatalf("emptying a route: %d %s", code, errS)
	}
	if after, _ := os.ReadFile(config.GlobalPath()); string(after) != string(before) {
		t.Fatal("a refused change rewrote the config")
	}
	if m, _ := filepath.Glob(config.GlobalPath() + ".bak-*"); len(m) == 0 {
		t.Fatal("no backup of the global config")
	}
}

// A route that names a missing backend makes the config fail to load;
// adding that account must still work, since it is the repair.
func TestAccountAddRepairsConfig(t *testing.T) {
	e := setup(t)
	isolate(t)
	p, _ := projects.Resolve(e.work, true)
	write := func(route string) {
		os.WriteFile(p.ConfigPath(), []byte(`{"kinds": {"review": {"route": [`+route+`]}}}`), 0o644)
	}
	write(`{"backend": "claude"}, {"backend": "codex-2"}`)
	if code, _, errS := e.cli(nil, "kinds"); code != 2 || !strings.Contains(errS, "unknown backend 'codex-2'") {
		t.Fatalf("broken config: %d %s", code, errS)
	}
	code, out, errS := e.cli(nil, "account", "add", "codex", "codex-2", "--kinds", "all")
	if code != 0 {
		t.Fatalf("add: %d\n%s%s", code, out, errS)
	}
	if code, out, errS := e.cli(nil, "route", "show", "review"); code != 0 || !strings.Contains(out, "project  claude -> codex-2") {
		t.Fatalf("after add: %d\n%s%s", code, out, errS)
	}

	// An add that leaves another problem in place is refused and writes nothing.
	write(`{"backend": "codex-3"}, {"backend": "zzz"}`)
	before, _ := os.ReadFile(config.GlobalPath())
	code, _, errS = e.cli(nil, "account", "add", "codex", "codex-3")
	if code != 2 || !strings.Contains(errS, "not saved") || !strings.Contains(errS, "unknown backend 'zzz'") {
		t.Fatalf("partial repair: %d %s", code, errS)
	}
	if after, _ := os.ReadFile(config.GlobalPath()); string(after) != string(before) {
		t.Fatal("a refused add changed the global config")
	}
}

func TestInitForceKeepsBackup(t *testing.T) {
	e := setup(t)
	e.writeGlobal(map[string]any{"backends": map[string]any{"mine": fakeBackend(t, "done", "")}})
	old, _ := os.ReadFile(config.GlobalPath())
	if code, out, _ := e.cli(nil, "init"); code != 0 || !strings.Contains(out, "already exists") {
		t.Fatalf("init: %d %s", code, out)
	}
	if m, _ := filepath.Glob(config.GlobalPath() + ".bak-*"); len(m) != 0 {
		t.Fatal("init without --force made a backup")
	}
	code, out, _ := e.cli(nil, "init", "--force")
	m, _ := filepath.Glob(config.GlobalPath() + ".bak-*")
	if code != 0 || len(m) != 1 || !strings.Contains(out, "the old file is kept as "+m[0]) {
		t.Fatalf("init --force: %d %s %v", code, out, m)
	}
	if kept, _ := os.ReadFile(m[0]); string(kept) != string(old) {
		t.Fatal("the backup does not hold the old config")
	}
}
