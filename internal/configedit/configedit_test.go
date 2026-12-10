package configedit

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"openrouting/internal/config"
	"openrouting/internal/ojson"
)

const globalText = `{
  "$comment": "keep me",
  "backends": {
    "zeta": {"extends": "codex", "env": {"CODEX_HOME": "~/.codex-z"}},
    "alpha": {"extends": "claude", "env": {"CLAUDE_CONFIG_DIR": "~/.claude-a"}}
  },
  "kinds": {
    "review": {"route": [{"backend": "zeta"}, {"backend": "alpha", "model": "opus"}]},
    "code": {"route": [{"backend": "zeta"}]}
  }
}
`

func setup(t *testing.T) (*Set, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("OPENROUTING_HOME", home)
	if err := os.WriteFile(config.GlobalPath(), []byte(globalText), 0o644); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(home, "projects", "p-1", "config.json")
	s, err := Open(project)
	if err != nil {
		t.Fatal(err)
	}
	return s, project
}

func names(steps []*ojson.Object) string {
	var out []string
	for _, s := range steps {
		out = append(out, StepString(s))
	}
	return strings.Join(out, " ")
}

func TestSaveKeepsOrderAndComments(t *testing.T) {
	s, _ := setup(t)
	b := ojson.NewObject()
	b.Set("extends", "claude")
	s.Global.SetBackend("beta", b)
	backup, err := s.Save(s.Global)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(config.GlobalPath())
	text := string(data)
	order := []string{`"$comment": "keep me"`, `"zeta"`, `"alpha"`, `"beta"`, `"kinds"`}
	last := -1
	for _, want := range order {
		i := strings.Index(text, want)
		if i <= last {
			t.Fatalf("%s out of order or missing:\n%s", want, text)
		}
		last = i
	}
	if old, _ := os.ReadFile(backup); string(old) != globalText {
		t.Fatalf("backup %q does not hold the old file", backup)
	}
	if st, _ := os.Stat(config.GlobalPath()); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}

func TestInvalidEditIsRefused(t *testing.T) {
	s, _ := setup(t)
	step, _ := ParseStep("nope:x")
	if err := s.SetRoute(s.Global, "review", []*ojson.Object{step}); err != nil {
		t.Fatal(err)
	}
	_, err := s.Save(s.Global)
	var ce *config.Error
	if !errors.As(err, &ce) || !strings.Contains(ce.Msg, "not saved") || !strings.Contains(ce.Msg, "unknown backend 'nope'") {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(config.GlobalPath()); string(data) != globalText {
		t.Fatal("refused save changed the file")
	}
	if m, _ := filepath.Glob(config.GlobalPath() + ".bak-*"); len(m) != 0 {
		t.Fatalf("refused save left backups %v", m)
	}
}

func TestBackupsArePruned(t *testing.T) {
	s, _ := setup(t)
	for i := 0; i < KeepBackups+3; i++ {
		if _, err := s.Save(s.Global); err != nil {
			t.Fatal(err)
		}
	}
	if m, _ := filepath.Glob(config.GlobalPath() + ".bak-*"); len(m) != KeepBackups {
		t.Fatalf("%d backups, want %d", len(m), KeepBackups)
	}
}

func TestRemoveBackend(t *testing.T) {
	s, _ := setup(t)
	if _, err := s.Global.RemoveBackend("zeta"); err == nil || !strings.Contains(err.Error(), "only step of kind 'code'") {
		t.Fatalf("removing the only step: %v", err)
	}
	changed, err := s.Global.RemoveBackend("alpha")
	if err != nil || strings.Join(changed, ",") != "review" {
		t.Fatalf("changed %v err %v", changed, err)
	}
	if r, _ := s.Route(s.Global, "review"); names(r) != "zeta" {
		t.Fatalf("review route %q", names(r))
	}
	if s.Global.HasBackend("alpha") {
		t.Fatal("alpha still there")
	}
	if _, err := s.Global.RemoveBackend("claude"); err == nil {
		t.Fatal("removed a built-in backend from a file that does not hold it")
	}
	if _, err := s.Save(s.Global); err != nil {
		t.Fatal(err)
	}
}

func TestRoutesAcrossLayers(t *testing.T) {
	s, _ := setup(t)
	// The project inherits the global route until it sets its own.
	r, err := s.Route(s.Project, "review")
	if err != nil || names(r) != "zeta alpha:opus" || s.RouteSource("review") != "global" {
		t.Fatalf("inherited %q (%s) %v", names(r), s.RouteSource("review"), err)
	}
	if r, _ := s.Route(s.Global, "debug"); names(r) != "claude:sonnet codex" || s.RouteSource("debug") != "built-in" {
		t.Fatalf("built-in debug %q", names(r))
	}
	r = Move(r, 1, 0)
	step, _ := ParseStep("claude:sonnet")
	r = Insert(r, step, 1)
	if err := s.SetRoute(s.Project, "review", r); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(s.Project); err != nil {
		t.Fatal(err)
	}
	s2, _ := Open(s.Project.Path)
	cfg, err := s2.Effective()
	if err != nil {
		t.Fatal(err)
	}
	if got := names(Steps(cfg.Obj("kinds").Obj("review").Val("route"))); got != "alpha:opus claude:sonnet zeta" {
		t.Fatalf("effective %q", got)
	}
	if s2.RouteSource("review") != "project" || cfg.Obj("kinds").Obj("review").Str("mode") != "read" {
		t.Fatal("project route should keep the inherited mode")
	}
	// The global route is untouched; clearing the project's brings it back.
	if r, _ := s2.Route(s2.Global, "review"); names(r) != "zeta alpha:opus" {
		t.Fatalf("global changed: %q", names(r))
	}
	if !s2.Project.ClearRoute("review") || s2.RouteSource("review") != "global" {
		t.Fatal("ClearRoute")
	}
	if err := s2.SetRoute(s2.Project, "nope", r); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestParseStep(t *testing.T) {
	for _, bad := range []string{"", ":m", "a:", "a b", "-x"} {
		if _, err := ParseStep(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	s, err := ParseStep("gateframe-build:gateframe/qwen-3.6")
	if err != nil || StepString(s) != "gateframe-build:gateframe/qwen-3.6" {
		t.Fatalf("%v %v", s, err)
	}
}
