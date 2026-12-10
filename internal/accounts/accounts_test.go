package accounts

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"openrouting/internal/config"
	"openrouting/internal/ojson"
)

// Fake CLIs: each signs in by creating a file in its login folder and logs
// every status call to $FAKE_LOG.
var fakes = map[string]string{
	"claude": `#!/bin/sh
dir="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
echo "claude $* $dir" >> "$FAKE_LOG"
case "$1 $2" in
"auth status")
  if [ -f "$dir/in" ]; then printf '{"loggedIn": true, "authMethod": "claude.ai", "email": "%s", "subscriptionType": "max"}\n' "$(cat "$dir/in")"; exit 0; fi
  printf '{"loggedIn": false, "authMethod": "none"}\n'; exit 1;;
"auth login") mkdir -p "$dir"; echo "me@example.com" > "$dir/in";;
esac
`,
	"codex": `#!/bin/sh
dir="${CODEX_HOME:-$HOME/.codex}"
echo "codex $* $dir" >> "$FAKE_LOG"
case "$1 $2" in
"login status") if [ -f "$dir/auth.json" ]; then echo "Logged in using ChatGPT"; exit 0; fi; echo "Not logged in"; exit 1;;
"login ") grep -q 'cli_auth_credentials_store = "file"' "$dir/config.toml" || exit 9; echo '{}' > "$dir/auth.json";;
esac
`,
	"opencode": `#!/bin/sh
printf '\n\033[90m┌\033[0m  Credentials ~/.local/share/opencode/auth.json\n│\n●  gateframe api\n│\n└  1 credentials\n\n'
`,
}

func setup(t *testing.T) (*ojson.Object, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake CLIs are shell scripts")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	os.MkdirAll(bin, 0o755)
	for name, text := range fakes {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("FAKE_LOG", filepath.Join(home, "log"))
	global, err := ojson.Decode([]byte(`{
	  "backends": {
	    "claude-2": {"extends": "claude", "env": {"CLAUDE_CONFIG_DIR": "~/.claude-2"}},
	    "claude-2b": {"extends": "claude-2", "description": "same login as claude-2"},
	    "codex-2": {"extends": "codex", "env": {"CODEX_HOME": "~/.codex-2"}},
	    "agy": {"command": ["agy", "-p", "{prompt}"], "prompt_via": "arg"},
	    "script": {"command": ["sh", "-c", "cat >/dev/null; echo STATUS: DONE"]}
	  },
	  "kinds": {"review": {"route": [{"backend": "claude-2"}, {"backend": "codex-2"}]}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Build(global.(*ojson.Object))
	if err != nil {
		t.Fatal(err)
	}
	return cfg, home
}

func calls(t *testing.T, home, prefix string) int {
	data, _ := os.ReadFile(filepath.Join(home, "log"))
	n := 0
	for _, l := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func TestList(t *testing.T) {
	cfg, _ := setup(t)
	accts := List(cfg)
	want := map[string]string{
		"claude": "claude|~/.claude (default)|architect,code,debug", "codex": "codex|~/.codex (default)|architect,code,debug", "opencode": "opencode|opencode's data folder|",
		"claude-2": "claude|~/.claude-2|review", "claude-2b": "claude|~/.claude-2|", "codex-2": "codex|~/.codex-2|review",
		"agy": "antigravity|the OS keyring|", "script": "-|-|",
	}
	if len(accts) != len(want) {
		t.Fatalf("%d accounts: %v", len(accts), Names(accts))
	}
	for _, a := range accts {
		cli := "-"
		if a.CLI != nil {
			cli = a.CLI.Name
		}
		if got := cli + "|" + a.Location() + "|" + strings.Join(a.Kinds, ","); got != want[a.Name] {
			t.Errorf("%s: %s, want %s", a.Name, got, want[a.Name])
		}
	}
	c2, _ := Find(accts, "claude-2")
	c2b, _ := Find(accts, "claude-2b")
	if c2.Key() != c2b.Key() {
		t.Fatal("an account that extends another shares its login")
	}
}

func TestCheckAllAndSignIn(t *testing.T) {
	cfg, home := setup(t)
	accts := List(cfg)
	st := CheckAll(context.Background(), cfg, accts)
	for name, want := range map[string]string{
		"claude": "not signed in", "claude-2": "not signed in", "codex-2": "not signed in",
		"opencode": "signed in (1 credentials)", "agy": "unknown (no status command)",
		"script": "unknown (not a CLI openroute manages)",
	} {
		if got := st[name].String(); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if n := calls(t, home, "claude auth status"); n != 2 {
		t.Fatalf("claude status ran %d times; claude-2 and claude-2b share a login", n)
	}

	for _, name := range []string{"claude-2", "codex-2"} {
		a, _ := Find(accts, name)
		cmd, err := LoginCommand(a, cfg.Obj("backends").Obj(name))
		if err != nil {
			t.Fatal(err)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s login: %v %s", name, err, out)
		}
		if s := Check(context.Background(), a, cfg.Obj("backends").Obj(name)); !s.SignedIn {
			t.Fatalf("%s after login: %v", name, s)
		}
	}
	st = CheckAll(context.Background(), cfg, accts)
	if st["claude-2"].String() != "signed in (me@example.com, max)" || st["codex-2"].String() != "signed in (ChatGPT)" {
		t.Fatalf("after login: %v / %v", st["claude-2"], st["codex-2"])
	}
	if st["claude"].SignedIn {
		t.Fatal("signing in claude-2 signed in the default account")
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "config.toml")); err == nil {
		t.Fatal("the default codex folder was touched")
	}
	agy, _ := Find(accts, "agy")
	if _, err := LoginCommand(agy, cfg.Obj("backends").Obj("agy")); err == nil || !strings.Contains(err.Error(), "OS keyring") {
		t.Fatalf("agy login: %v", err)
	}
}

func TestCheckMissingAndTimeout(t *testing.T) {
	cfg, home := setup(t)
	accts := List(cfg)
	os.Remove(filepath.Join(home, "bin", "codex"))
	a, _ := Find(accts, "codex-2")
	if s := Check(context.Background(), a, cfg.Obj("backends").Obj("codex-2")); s.State != "not installed" {
		t.Fatalf("missing codex: %v", s)
	}
	os.WriteFile(filepath.Join(home, "bin", "claude"), []byte("#!/bin/sh\nexec sleep 5\n"), 0o755)
	old := StatusTimeout
	StatusTimeout = 200 * time.Millisecond
	defer func() { StatusTimeout = old }()
	c, _ := Find(accts, "claude")
	if s := Check(context.Background(), c, cfg.Obj("backends").Obj("claude")); s.String() != "error (status check timed out)" {
		t.Fatalf("hung claude: %v", s)
	}
}

func TestPrepareCodex(t *testing.T) {
	_, home := setup(t)
	codex := CLIByName("codex")
	cases := map[string]string{
		"": `cli_auth_credentials_store = "file"` + "\n",
		"cli_auth_credentials_store = \"keyring\"\n":    `cli_auth_credentials_store = "file"` + "\n",
		"model = \"o3\"\n[profiles.x]\nmodel = \"y\"\n": `cli_auth_credentials_store = "file"` + "\nmodel = \"o3\"\n[profiles.x]\nmodel = \"y\"\n",
	}
	i := 0
	for before, after := range cases {
		i++
		dir := filepath.Join(home, ".codex-t"+string(rune('0'+i)))
		if before != "" {
			os.MkdirAll(dir, 0o700)
			os.WriteFile(filepath.Join(dir, "config.toml"), []byte(before), 0o600)
		}
		if err := Prepare(Account{Name: "x", CLI: codex, Dir: dir}); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "config.toml")); string(got) != after {
			t.Errorf("before %q: got %q", before, got)
		}
	}
	if err := Prepare(Account{Name: "codex", CLI: codex}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
		t.Fatal("Prepare created the default folder")
	}
}

func TestConnectionTest(t *testing.T) {
	cfg, _ := setup(t)
	a, err := Test(cfg, "script", nil, 30)
	if err != nil || a.Outcome != "done" || ExitCode(a) != 0 {
		t.Fatalf("%+v %v", a, err)
	}
	limited, _ := ojson.Decode([]byte(`{"backends": {"lim": {"command": ["sh", "-c", "echo 'usage limit reached' >&2; exit 1"],
	  "limit_patterns": ["usage limit"]}}}`))
	cfg2, _ := config.Build(limited.(*ojson.Object))
	if a, _ := Test(cfg2, "lim", nil, 30); a.Outcome != "unavailable" || ExitCode(a) != 4 {
		t.Fatalf("limit: %+v", a)
	}
	if _, err := Test(cfg, "nope", nil, 30); err == nil {
		t.Fatal("unknown backend accepted")
	}
}

func TestParseStatus(t *testing.T) {
	for _, c := range []struct {
		cli, out string
		code     int
		want     string
	}{
		{"claude", "warning: x\n{\"loggedIn\": true, \"authMethod\": \"console\"}", 0, "signed in (console)"},
		{"claude", "not json", 1, "error (not json)"},
		{"codex", "Error: bad config\n", 1, "error (Error: bad config)"},
		{"codex", "Logged in using an API key - sk-proj-***ABCDE\n", 0, "signed in (API key)"},
		{"opencode", "└  0 credentials", 0, "not signed in"},
	} {
		if got := parseStatus(c.cli, c.out, c.code).String(); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.cli, c.out, got, c.want)
		}
	}
}
