// Package accounts finds the agent-CLI logins that openroute's backends use,
// checks whether each one is signed in, signs in, and tests a backend.
package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"openrouting/internal/ojson"
	"openrouting/internal/runner"
)

// StatusTimeout bounds one status check.
var StatusTimeout = 20 * time.Second

// CLI describes one agent CLI and where it keeps its login.
type CLI struct {
	Name       string   // claude, codex, opencode, antigravity
	Exe        string   // executable name
	Base       string   // built-in backend that new accounts extend ("" = none)
	DirEnv     string   // env var that moves the login folder ("" = cannot)
	DefaultDir string   // login folder when DirEnv is unset
	Login      []string // sign-in command (nil = none)
	Status     []string // status command (nil = none)
	Note       string   // why a second account is not offered, when DirEnv is ""
}

// Multi reports whether the CLI can hold several accounts on one machine.
func (c *CLI) Multi() bool { return c.DirEnv != "" }

// CLIs are the CLIs openroute knows how to manage.
var CLIs = []*CLI{
	{Name: "claude", Exe: "claude", Base: "claude", DirEnv: "CLAUDE_CONFIG_DIR", DefaultDir: "~/.claude",
		Login: []string{"claude", "auth", "login"}, Status: []string{"claude", "auth", "status", "--json"}},
	{Name: "codex", Exe: "codex", Base: "codex", DirEnv: "CODEX_HOME", DefaultDir: "~/.codex",
		Login: []string{"codex", "login"}, Status: []string{"codex", "login", "status"}},
	{Name: "opencode", Exe: "opencode", Base: "opencode", DefaultDir: "opencode's data folder",
		Login: []string{"opencode", "auth", "login"}, Status: []string{"opencode", "auth", "list"},
		Note: "opencode keeps one login store per machine; add providers to it with `opencode auth login`"},
	{Name: "antigravity", Exe: "agy", DefaultDir: "the OS keyring",
		Note: "Antigravity keeps one login per machine in the OS keyring; for several Gemini accounts use API keys (GEMINI_API_KEY) instead"},
}

// CLIByName finds a CLI by name or executable name.
func CLIByName(name string) *CLI {
	for _, c := range CLIs {
		if c.Name == name || c.Exe == name {
			return c
		}
	}
	return nil
}

// CLIOf is the CLI a backend runs, from its command's program name; nil if unknown.
func CLIOf(backend *ojson.Object) *CLI {
	cmd, _ := backend.Val("command").([]any)
	if len(cmd) == 0 {
		return nil
	}
	exe := strings.ToLower(filepath.Base(ojson.Str(cmd[0])))
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		exe = strings.TrimSuffix(exe, ext)
	}
	return CLIByName(exe)
}

// Account is a backend seen as a login: which CLI it runs and where that CLI keeps the login.
type Account struct {
	Name        string   // backend name
	CLI         *CLI     // nil when the backend runs another program
	Dir         string   // login folder as configured, e.g. "~/.claude-2"; "" = the CLI's default
	Extends     string   // backend it extends, if any
	Description string   //
	Kinds       []string // kinds whose route uses the backend
}

// Location is the login folder for display.
func (a Account) Location() string {
	switch {
	case a.CLI == nil:
		return "-"
	case a.Dir != "":
		return a.Dir
	case a.CLI.Multi():
		return a.CLI.DefaultDir + " (default)"
	}
	return a.CLI.DefaultDir
}

// Key identifies the login: backends with the same key share one sign-in.
func (a Account) Key() string {
	if a.CLI == nil {
		return "backend:" + a.Name
	}
	return a.CLI.Name + "|" + filepath.Clean(runner.ExpandHome(a.Dir))
}

// List is every backend of an effective config as an account, in config order.
func List(cfg *ojson.Object) []Account {
	backends := cfg.Obj("backends")
	kinds := cfg.Obj("kinds")
	var out []Account
	for _, name := range backends.Keys() {
		b := backends.Obj(name)
		a := Account{Name: name, CLI: CLIOf(b), Extends: b.Str("extends"), Description: b.Str("description")}
		if a.CLI != nil && a.CLI.DirEnv != "" {
			a.Dir, _ = b.Obj("env").Val(a.CLI.DirEnv).(string)
		}
		for _, k := range kinds.Keys() {
			for _, s := range kinds.Obj(k).List("route") {
				if st, ok := s.(*ojson.Object); ok && st.Str("backend") == name {
					a.Kinds = append(a.Kinds, k)
					break
				}
			}
		}
		out = append(out, a)
	}
	return out
}

// Find is the account named name, or false.
func Find(accts []Account, name string) (Account, bool) {
	for _, a := range accts {
		if a.Name == name {
			return a, true
		}
	}
	return Account{}, false
}

// Env is the environment the backend's CLI runs with: ours plus the backend's env.
func Env(backend *ojson.Object) []string {
	env := os.Environ()
	extra := backend.Obj("env")
	for _, k := range extra.Keys() {
		env = setEnv(env, k, runner.ExpandHome(ojson.Str(extra.Val(k))))
	}
	return env
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := env[:0:0]
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	return append(out, prefix+value)
}

// ------------------------------------------------------------------ status

// Status is the result of a login check.
type Status struct {
	State    string // "signed in", "not signed in", "not installed", "unknown" or "error"
	Detail   string
	SignedIn bool
}

func (s Status) String() string {
	if s.Detail == "" {
		return s.State
	}
	return s.State + " (" + s.Detail + ")"
}

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func firstLine(s string) string {
	s = strings.TrimSpace(ansiRE.ReplaceAllString(s, ""))
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

// Check asks the account's CLI whether it is signed in.
func Check(ctx context.Context, a Account, backend *ojson.Object) Status {
	if a.CLI == nil {
		return Status{State: "unknown", Detail: "not a CLI openroute manages"}
	}
	if len(a.CLI.Status) == 0 {
		return Status{State: "unknown", Detail: "no status command"}
	}
	exe, err := exec.LookPath(a.CLI.Exe)
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return Status{State: "not installed", Detail: "'" + a.CLI.Exe + "' not found on PATH"}
	}
	ctx, cancel := context.WithTimeout(ctx, StatusTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, a.CLI.Status[1:]...)
	cmd.Env = Env(backend)
	cmd.Stdin = nil
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return Status{State: "error", Detail: "status check timed out"}
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		code = ee.ExitCode()
	} else if runErr != nil {
		return Status{State: "error", Detail: runErr.Error()}
	}
	return parseStatus(a.CLI.Name, out.String(), code)
}

func parseStatus(cli, out string, code int) Status {
	switch cli {
	case "claude":
		var st map[string]any
		start := strings.Index(out, "{")
		if start < 0 || json.Unmarshal([]byte(out[start:]), &st) != nil {
			return Status{State: "error", Detail: firstLine(out)}
		}
		if in, _ := st["loggedIn"].(bool); !in {
			return Status{State: "not signed in"}
		}
		var parts []string
		for _, k := range []string{"email", "emailAddress", "subscriptionType", "authMethod"} {
			if v, ok := st[k].(string); ok && v != "" {
				parts = append(parts, v)
				if k == "subscriptionType" {
					break // the plan says more than the auth method
				}
			}
		}
		return Status{State: "signed in", Detail: strings.Join(parts, ", "), SignedIn: true}
	case "codex":
		line := firstLine(out)
		if code == 0 {
			detail := strings.TrimPrefix(line, "Logged in using ")
			if strings.Contains(strings.ToLower(detail), "api key") {
				detail = "API key" // codex prints part of the key; do not repeat it
			}
			return Status{State: "signed in", Detail: detail, SignedIn: true}
		}
		if strings.Contains(strings.ToLower(out), "not logged in") {
			return Status{State: "not signed in"}
		}
		return Status{State: "error", Detail: line}
	case "opencode":
		m := regexp.MustCompile(`(\d+)\s+credentials?`).FindStringSubmatch(ansiRE.ReplaceAllString(out, ""))
		if code != 0 || m == nil {
			return Status{State: "error", Detail: firstLine(out)}
		}
		if m[1] == "0" {
			return Status{State: "not signed in"}
		}
		return Status{State: "signed in", Detail: m[0], SignedIn: true}
	}
	return Status{State: "unknown"}
}

// CheckAll checks every account at once; accounts that share a login are checked once.
// The result is keyed by account name.
func CheckAll(ctx context.Context, cfg *ojson.Object, accts []Account) map[string]Status {
	byKey := map[string]Status{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for _, a := range accts {
		if seen[a.Key()] {
			continue
		}
		seen[a.Key()] = true
		wg.Add(1)
		go func(a Account) {
			defer wg.Done()
			st := Check(ctx, a, cfg.Obj("backends").Obj(a.Name))
			mu.Lock()
			byKey[a.Key()] = st
			mu.Unlock()
		}(a)
	}
	wg.Wait()
	out := map[string]Status{}
	for _, a := range accts {
		out[a.Name] = byKey[a.Key()]
	}
	return out
}

// ------------------------------------------------------------------ sign in

// codexFileStore makes codex keep its login in <CODEX_HOME>/auth.json; without it
// a second account would share the OS keyring entry with the first.
const codexFileStore = `cli_auth_credentials_store = "file"`

var codexStoreRE = regexp.MustCompile(`(?m)^[ \t]*cli_auth_credentials_store[ \t]*=.*$`)

// Prepare readies an account's own login folder before sign-in: it creates the
// folder and, for codex, makes codex keep the login in a file there. The CLI's
// default folder is left alone.
func Prepare(a Account) error {
	if a.CLI == nil || a.Dir == "" {
		return nil
	}
	dir := runner.ExpandHome(a.Dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if a.CLI.Name != "codex" {
		return nil
	}
	path := filepath.Join(dir, "config.toml")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	text := string(data)
	switch {
	case codexStoreRE.MatchString(text):
		text = codexStoreRE.ReplaceAllString(text, codexFileStore)
	default:
		// Top-level keys must come before any [table], so it goes first.
		text = codexFileStore + "\n" + text
	}
	if text == string(data) {
		return nil
	}
	return os.WriteFile(path, []byte(text), 0o600)
}

// LoginCommand is the CLI's sign-in command with the account's environment;
// the caller connects it to the terminal and runs it.
func LoginCommand(a Account, backend *ojson.Object) (*exec.Cmd, error) {
	if a.CLI == nil {
		return nil, fmt.Errorf("backend '%s' does not run a CLI openroute can sign in to", a.Name)
	}
	if len(a.CLI.Login) == 0 {
		return nil, fmt.Errorf("%s: %s", a.CLI.Name, a.CLI.Note)
	}
	exe, err := exec.LookPath(a.CLI.Exe)
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return nil, fmt.Errorf("'%s' not found on PATH", a.CLI.Exe)
	}
	if err := Prepare(a); err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, a.CLI.Login[1:]...)
	cmd.Env = Env(backend)
	return cmd, nil
}

// ------------------------------------------------------------------ test

// TestPrompt is the read-only brief a connection test sends.
const TestPrompt = "This is a connection test from openroute. Do not read files or run commands.\n" +
	"Reply with exactly these four lines and nothing else:\n" +
	"STATUS: DONE\nEVIDENCE: connection test\nASSUMPTIONS: none\nBLOCKERS: none\n"

// Test sends TestPrompt to backend name in read mode, from an empty temp folder.
func Test(cfg *ojson.Object, name string, model *string, ttl int) (runner.Attempt, error) {
	backend := cfg.Obj("backends").Obj(name)
	if backend == nil {
		return runner.Attempt{}, fmt.Errorf("unknown backend '%s'", name)
	}
	dir, err := os.MkdirTemp("", "openroute-test-")
	if err != nil {
		return runner.Attempt{}, err
	}
	defer os.RemoveAll(dir)
	return runner.RunBackend(name, backend, model, "read", TestPrompt, dir, ttl, ""), nil
}

// ExitCode maps a test's outcome to openroute's run exit codes.
func ExitCode(a runner.Attempt) int {
	switch a.Outcome {
	case "done":
		return 0
	case "no_status":
		return runner.ExitNoStatus
	case "unavailable", "missing":
		return runner.ExitAllUnavailable
	case "timeout":
		return runner.ExitTimeout
	}
	return 1
}

// Names is the sorted account names.
func Names(accts []Account) []string {
	out := make([]string, 0, len(accts))
	for _, a := range accts {
		out = append(out, a.Name)
	}
	sort.Strings(out)
	return out
}
