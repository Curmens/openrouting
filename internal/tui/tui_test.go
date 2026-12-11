package tui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"openrouting/internal/accounts"
	"openrouting/internal/config"
	"openrouting/internal/configedit"
	"openrouting/internal/ojson"
)

// driver feeds key presses to the model and runs the commands they return,
// as Bubble Tea would; commands that wait (cursor blink) are dropped.
type driver struct {
	t    *testing.T
	m    *Model
	quit bool
}

func keyMsg(s string) tea.KeyPressMsg {
	switch s {
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	r := []rune(s)[0]
	k := tea.KeyPressMsg{Code: unicode.ToLower(r), Text: s}
	if unicode.IsUpper(r) {
		k.Mod = tea.ModShift
		k.ShiftedCode = r
	}
	return k
}

func (d *driver) keys(keys ...string) {
	for _, k := range keys {
		d.send(keyMsg(k))
	}
}

// typeText types s one character at a time.
func (d *driver) typeText(s string) {
	for _, r := range s {
		d.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func (d *driver) send(msg tea.Msg) {
	_, cmd := d.m.Update(msg)
	d.run(cmd, 0)
}

var cmdType = reflect.TypeOf(tea.Cmd(nil))

func (d *driver) run(cmd tea.Cmd, depth int) {
	if cmd == nil || depth > 30 {
		return
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-ch:
	case <-time.After(150 * time.Millisecond):
		return
	}
	if msg == nil {
		return
	}
	if _, ok := msg.(tea.QuitMsg); ok {
		d.quit = true
		return
	}
	// tea.Batch and tea.Sequence results are lists of commands.
	if rv := reflect.ValueOf(msg); rv.Kind() == reflect.Slice && rv.Type().Elem() == cmdType {
		for i := 0; i < rv.Len(); i++ {
			d.run(rv.Index(i).Interface().(tea.Cmd), depth+1)
		}
		return
	}
	_, next := d.m.Update(msg)
	d.run(next, depth+1)
}

func (d *driver) view() string { return d.m.View().Content }

type fakes struct {
	checks   int
	signedIn map[string]bool
	tests    map[string]TestResult
	loginErr error
}

func start(t *testing.T, global string) (*driver, *fakes, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("OPENROUTING_HOME", filepath.Join(home, "or"))
	t.Setenv("HOME", home)
	t.Setenv("OPENROUTING_PROJECT", "")
	os.MkdirAll(filepath.Join(home, "or"), 0o755)
	if global != "" {
		os.WriteFile(config.GlobalPath(), []byte(global), 0o644)
	}
	work := filepath.Join(home, "work")
	os.MkdirAll(work, 0o755)
	f := &fakes{signedIn: map[string]bool{}, tests: map[string]TestResult{}}
	m, err := New(Options{
		Cwd: work,
		Check: func(cfg *ojson.Object, accts []accounts.Account) map[string]accounts.Status {
			f.checks++
			out := map[string]accounts.Status{}
			for _, a := range accts {
				if f.signedIn[a.Name] {
					out[a.Name] = accounts.Status{State: "signed in", SignedIn: true}
				} else {
					out[a.Name] = accounts.Status{State: "not signed in"}
				}
			}
			return out
		},
		Test: func(name string) TestResult {
			if r, ok := f.tests[name]; ok {
				return r
			}
			return TestResult{Outcome: "done", Status: "DONE", Seconds: 1.5}
		},
		Login: func(a accounts.Account, b *ojson.Object) (*exec.Cmd, error) {
			if f.loginErr != nil {
				return nil, f.loginErr
			}
			f.signedIn[a.Name] = true
			return exec.Command("true"), nil
		},
		Exec: func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
			return func() tea.Msg { return done(cmd.Run()) }
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := &driver{t: t, m: m}
	d.run(m.Init(), 0)
	return d, f, home
}

func readGlobal(t *testing.T) *ojson.Object {
	o, err := config.ReadJSON(config.GlobalPath())
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func routeOf(o *ojson.Object, kind string) string {
	var parts []string
	for _, s := range configedit.Steps(o.Obj("kinds").Obj(kind).Val("route")) {
		parts = append(parts, configedit.StepString(s))
	}
	return strings.Join(parts, " ")
}

func (d *driver) selectAccount(name string) {
	for i, a := range d.m.accts {
		if a.Name == name {
			d.m.acctSel = i
			return
		}
	}
	d.t.Fatalf("no account %s", name)
}

func TestAddAccountWizard(t *testing.T) {
	d, f, home := start(t, "")
	if f.checks != 1 || !strings.Contains(d.view(), "Overview") {
		t.Fatalf("start: %d checks\n%s", f.checks, d.view())
	}
	d.keys("2", "a")
	if d.m.form == nil {
		t.Fatal("a did not open the form")
	}
	d.keys("enter") // CLI: claude
	d.typeText("claude-9")
	d.keys("enter", "enter") // name; empty folder
	d.keys("space", "enter") // routes: review
	d.typeText("opus")
	d.keys("enter", "enter") // model; save in global
	if d.m.form != nil {
		t.Fatalf("form still open:\n%s", d.view())
	}
	if !strings.Contains(d.m.flash, "added claude-9") {
		t.Fatalf("flash %q", d.m.flash)
	}
	g := readGlobal(t)
	b := g.Obj("backends").Obj("claude-9")
	if b.Str("extends") != "claude" || b.Obj("env").Str("CLAUDE_CONFIG_DIR") != "~/.claude-9" {
		t.Fatalf("backend: %s", ojson.Marshal(b))
	}
	if got := routeOf(g, "review"); got != "codex claude:opus claude-9:opus" {
		t.Fatalf("review route %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude-9")); err != nil {
		t.Fatal("login folder not created")
	}
	if a, _ := d.m.selected(); a.Name != "claude-9" || f.checks != 2 {
		t.Fatalf("selected %s, %d checks", a.Name, f.checks)
	}
}

func TestAddAccountWizardProjectScope(t *testing.T) {
	d, _, _ := start(t, "")
	d.keys("2", "a")
	d.keys("enter") // CLI: claude
	d.typeText("claude-8")
	d.keys("enter", "enter", "enter", "enter") // name; empty folder; no routes; no model
	if v := d.view(); !strings.Contains(v, "Where should it be saved?") || !strings.Contains(v, "project config: only "+d.m.project.Name) {
		t.Fatalf("scope question missing or unnamed:\n%s", v)
	}
	d.keys("down", "enter") // project
	if d.m.form != nil || !strings.Contains(d.m.flash, "added claude-8") {
		t.Fatalf("form open %v, flash %q", d.m.form != nil, d.m.flash)
	}
	if src := d.m.set.BackendSource("claude-8"); src != "project" {
		t.Fatalf("claude-8 saved in %s config", src)
	}
	if readGlobal(t).Obj("backends").Has("claude-8") {
		t.Fatal("claude-8 also written to the global config")
	}
}

func TestWizardRefusesExistingName(t *testing.T) {
	d, _, _ := start(t, "")
	d.keys("2", "a", "enter")
	d.typeText("codex")
	d.keys("enter")
	if d.m.form == nil || !strings.Contains(d.view(), "already exists") {
		t.Fatalf("duplicate name accepted:\n%s", d.view())
	}
	d.keys("esc")
	if d.m.form != nil || d.m.flash != "cancelled" {
		t.Fatal("esc did not cancel")
	}
	if _, err := os.Stat(config.GlobalPath()); err == nil {
		t.Fatal("a cancelled wizard wrote the config")
	}
}

const twoAccounts = `{
  "$comment": "test config",
  "backends": {"claude-2": {"extends": "claude", "env": {"CLAUDE_CONFIG_DIR": "~/.claude-2"}}},
  "kinds": {"review": {"route": [{"backend": "claude", "model": "opus"}, {"backend": "claude-2", "model": "opus"}, {"backend": "codex"}]}}
}`

func TestReorderAndSaveRoute(t *testing.T) {
	d, _, _ := start(t, twoAccounts)
	d.keys("3", "enter") // routes; review's steps
	d.keys("J", "J")     // claude:opus to the end
	if !strings.Contains(d.view(), "Unsaved: review") {
		t.Fatalf("no unsaved marker:\n%s", d.view())
	}
	d.keys("w")
	g := readGlobal(t)
	if got := routeOf(g, "review"); got != "claude-2:opus codex claude:opus" || g.Str("$comment") != "test config" {
		t.Fatalf("saved %q, comment %q", got, g.Str("$comment"))
	}
	// Change a model in this project's config only.
	d.keys("p", "up", "up", "m")
	if d.m.form == nil {
		t.Fatal("m did not open the model form")
	}
	for range "opus" {
		d.send(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	d.typeText("sonnet")
	d.keys("enter", "w")
	if d.m.set.RouteSource("review") != "project" {
		t.Fatalf("route source %s; flash %q", d.m.set.RouteSource("review"), d.m.flash)
	}
	cfg, _ := d.m.set.Effective()
	if got := routeOf(cfg, "review"); got != "claude-2:sonnet codex claude:opus" {
		t.Fatalf("project route %q", got)
	}
	if got := routeOf(readGlobal(t), "review"); got != "claude-2:opus codex claude:opus" {
		t.Fatalf("global changed to %q", got)
	}
}

func TestRouteEditGuards(t *testing.T) {
	d, _, _ := start(t, `{"backends": {"x": {"command": ["true"]}}, "kinds": {"review": {"route": [{"backend": "x"}]}}}`)
	d.keys("3", "enter", "d")
	if !strings.Contains(d.m.flash, "at least one step") {
		t.Fatalf("removed the last step: %q", d.m.flash)
	}
	d.keys("a")
	if d.m.form == nil {
		t.Fatal("a did not open the add-step form")
	}
	d.keys("enter", "enter") // first backend, no model
	if d.m.form != nil || len(d.m.draft["review"]) != 2 {
		t.Fatalf("draft %v", d.m.draft)
	}
	d.keys("p")
	if !strings.Contains(d.m.flash, "save (w) or discard (u)") || d.m.useProject {
		t.Fatal("switched config with unsaved changes")
	}
	d.keys("q")
	if d.quit || !strings.Contains(d.m.flash, "press q again") {
		t.Fatal("quit with unsaved changes on the first q")
	}
	d.keys("q")
	if !d.quit {
		t.Fatal("second q did not quit")
	}
}

func TestInvalidRouteSaveIsRefused(t *testing.T) {
	d, _, _ := start(t, twoAccounts)
	before, _ := os.ReadFile(config.GlobalPath())
	step := ojson.NewObject()
	step.Set("backend", "gone")
	d.m.draft["review"] = []*ojson.Object{step}
	d.keys("3", "w")
	if !d.m.flashBad || !strings.Contains(d.m.flash, "unknown backend 'gone'") {
		t.Fatalf("flash %q", d.m.flash)
	}
	if after, _ := os.ReadFile(config.GlobalPath()); string(after) != string(before) {
		t.Fatal("a refused save changed the file")
	}
	if len(d.m.draft) != 1 {
		t.Fatal("a refused save dropped the draft")
	}
}

func TestSignInTestAndRemove(t *testing.T) {
	d, f, _ := start(t, twoAccounts)
	d.keys("2")
	d.selectAccount("claude-2")
	d.keys("l")
	if !d.m.status["claude-2"].SignedIn || !strings.Contains(d.m.flash, "sign-in finished") {
		t.Fatalf("after sign-in: %v %q", d.m.status["claude-2"], d.m.flash)
	}
	d.keys("t")
	if r := d.m.tests["claude-2"]; r.Outcome != "done" || !strings.Contains(d.view(), "DONE in 1.5s") {
		t.Fatalf("test: %+v\n%s", r, d.view())
	}
	f.tests["codex"] = TestResult{Outcome: "unavailable", Reason: "looks like a usage/auth limit ('rate limit')"}
	d.selectAccount("codex")
	d.keys("t")
	if !d.m.flashBad || !strings.Contains(d.m.flash, "codex: unavailable") {
		t.Fatalf("failed test flash %q", d.m.flash)
	}
	f.loginErr = errors.New("'codex' not found on PATH")
	d.keys("l")
	if !strings.Contains(d.m.flash, "not found on PATH") {
		t.Fatalf("login error flash %q", d.m.flash)
	}
	d.keys("d")
	if !strings.Contains(d.m.flash, "built in") || d.m.form != nil {
		t.Fatal("offered to remove a built-in backend")
	}
	d.selectAccount("claude-2")
	d.keys("d")
	if d.m.form == nil {
		t.Fatal("d did not ask")
	}
	d.keys("y")
	g := readGlobal(t)
	if g.Obj("backends").Has("claude-2") || routeOf(g, "review") != "claude:opus codex" {
		t.Fatalf("after remove: %s", ojson.Marshal(g))
	}
	if _, ok := accounts.Find(d.m.accts, "claude-2"); ok {
		t.Fatal("still listed")
	}
}

func TestBrokenConfig(t *testing.T) {
	d, _, _ := start(t, `{"backends": {"a": {"extends": "nope"}}}`)
	if !strings.Contains(d.view(), "does not load") || !strings.Contains(d.view(), "extends unknown backend") {
		t.Fatalf("view:\n%s", d.view())
	}
	d.keys("2", "a", "l", "t", "d", "3", "enter", "J", "w", "4", "e", "p", "enter", "5", "n", "esc", "6")
	if !strings.Contains(d.view(), "Same from the command line") {
		t.Fatalf("help:\n%s", d.view())
	}
	d.keys("q")
	if !d.quit {
		t.Fatal("q did not quit")
	}
}

func TestViewFits(t *testing.T) {
	d, _, _ := start(t, twoAccounts)
	d.send(tea.WindowSizeMsg{Width: 60, Height: 20})
	for _, tab := range []string{"1", "2", "3", "4", "5", "6"} {
		d.keys(tab)
		v := d.m.View()
		if !v.AltScreen {
			t.Fatal("not in the alternate screen")
		}
		for _, line := range strings.Split(v.Content, "\n") {
			if w := len([]rune(stripANSI(line))); w > 60 {
				t.Fatalf("tab %s: line wider than 60 (%d): %q", tab, w, stripANSI(line))
			}
		}
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	esc := false
	for _, r := range s {
		switch {
		case r == 0x1b:
			esc = true
		case esc && ((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')):
			esc = false
		case !esc:
			b.WriteRune(r)
		}
	}
	return b.String()
}
