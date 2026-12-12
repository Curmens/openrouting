package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func reviewRoute(t *testing.T, view RoutesView) RouteKind {
	t.Helper()
	for _, kind := range view.Kinds {
		if kind.Name == "review" {
			return kind
		}
	}
	t.Fatal("missing review kind")
	return RouteKind{}
}

func TestRoutesServiceListSaveReset(t *testing.T) {
	t.Setenv("OPENROUTING_HOME", t.TempDir())
	svc := &RoutesService{}
	view, err := svc.List("")
	if err != nil {
		t.Fatal(err)
	}
	builtIn := reviewRoute(t, view)
	if builtIn.Source != "built-in" || builtIn.GlobalSets || len(builtIn.Steps) < 2 {
		t.Fatalf("unexpected built-in review route: %+v", builtIn)
	}
	steps, err := svc.LayerRoute("", "review", false)
	if err != nil || !slices.Equal(steps, builtIn.Steps) {
		t.Fatalf("LayerRoute = %+v, %v; want %+v", steps, err, builtIn.Steps)
	}
	view, err = svc.Save("", "review", false, []StepEdit{
		{From: 1, Backend: steps[1].Backend, Model: steps[1].Model},
		{From: 0, Backend: steps[0].Backend, Model: steps[0].Model},
	})
	if err != nil {
		t.Fatal(err)
	}
	global := reviewRoute(t, view)
	if global.Source != "global" || !global.GlobalSets || !slices.Equal(global.Steps, []RouteStep{steps[1], steps[0]}) {
		t.Fatalf("unexpected reordered review route: %+v", global)
	}
	view, err = svc.Reset("", "review", false)
	if err != nil {
		t.Fatal(err)
	}
	reset := reviewRoute(t, view)
	if reset.Source != "built-in" || reset.GlobalSets || !slices.Equal(reset.Steps, builtIn.Steps) {
		t.Fatalf("unexpected reset review route: %+v", reset)
	}
	if _, err := svc.Reset("", "review", false); err == nil || err.Error() != "the global config does not set a route for 'review'" {
		t.Fatalf("second Reset returned %v", err)
	}
}

func TestRoutesServiceSaveKeptStep(t *testing.T) {
	t.Setenv("OPENROUTING_HOME", t.TempDir())
	s, _, err := openSet("", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Global.Path, []byte(`{
		"backends": {"codex": {"agent_args": ["--agent", "{agent}"]}},
		"kinds": {"review": {"route": [{"backend": "codex", "agent": "x"}]}}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &RoutesService{}
	for _, model := range []string{"m", ""} {
		view, err := svc.Save("", "review", false, []StepEdit{{From: 0, Backend: "codex", Model: model}})
		if err != nil {
			t.Fatal(err)
		}
		text := "codex"
		if model != "" {
			text += ":" + model
		}
		want := []RouteStep{{Backend: "codex", Model: model, Agent: "x", Text: text}}
		if got := reviewRoute(t, view).Steps; !slices.Equal(got, want) {
			t.Fatalf("Save with model %q: steps = %+v, want %+v", model, got, want)
		}
	}
}

func TestRoutesServiceSaveRejectsInvalidEdits(t *testing.T) {
	t.Setenv("OPENROUTING_HOME", t.TempDir())
	svc := &RoutesService{}
	for _, tt := range []struct {
		name, kind string
		steps      []StepEdit
		want       string
	}{
		{"empty route", "review", []StepEdit{}, "needs at least one route step"},
		{"bad backend", "review", []StepEdit{{From: -1, Backend: "bad name"}}, "bad step 1: invalid backend name"},
		{"bad index", "review", []StepEdit{{From: 99, Backend: "codex"}}, "bad step 1: step index 99 out of range"},
		{"unknown kind", "nope", []StepEdit{{From: -1, Backend: "codex"}}, "unknown kind 'nope'"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Save("", tt.kind, false, tt.steps); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Save returned %v, want error containing %q", err, tt.want)
			}
		})
	}
}
