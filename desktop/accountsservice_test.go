package main

import (
	"path/filepath"
	"testing"

	"openrouting/internal/configedit"
)

func TestAccountsService(t *testing.T) {
	t.Setenv("OPENROUTING_HOME", t.TempDir())
	svc := &AccountsService{}
	find := func(view AccountsView, name string) (AccountRow, bool) {
		for _, row := range view.Accounts {
			if row.Name == name {
				return row, true
			}
		}
		return AccountRow{}, false
	}
	reviewRoute := func() []string {
		t.Helper()
		s, err := configedit.Open("")
		if err != nil {
			t.Fatal(err)
		}
		steps, err := s.Route(s.Global, "review")
		if err != nil {
			t.Fatal(err)
		}
		route := make([]string, 0, len(steps))
		for _, step := range steps {
			route = append(route, step.Str("backend"))
		}
		return route
	}

	view, err := svc.List("")
	if err != nil {
		t.Fatal(err)
	}
	if row, ok := find(view, "claude"); !ok || row.Source != "built-in" || row.Removable {
		t.Fatalf("expected non-removable built-in claude, got %+v (found: %t)", row, ok)
	}

	before := reviewRoute()
	req := AddRequest{CLI: "codex", Name: "codex-9", Dir: filepath.Join(t.TempDir(), "codex-9"), Kinds: []string{"review"}}
	view, err = svc.Add("", req)
	if err != nil {
		t.Fatal(err)
	}
	if row, ok := find(view, req.Name); !ok || row.Source != "global" || !row.Removable {
		t.Fatalf("expected removable global %s, got %+v (found: %t)", req.Name, row, ok)
	}
	after := reviewRoute()
	if len(after) != len(before)+1 || after[len(before)] != req.Name {
		t.Fatalf("expected %s appended to review route %v, got %v", req.Name, before, after)
	}
	for i, backend := range before {
		if after[i] != backend {
			t.Fatalf("adding %s changed existing review route %v to %v", req.Name, before, after)
		}
	}
	if _, err := svc.Add("", req); err == nil {
		t.Fatal("adding an existing name succeeded")
	}
	if _, err := svc.Remove("", "claude", false); err == nil || err.Error() != "backend 'claude' is built in and cannot be removed" {
		t.Fatalf("removing built-in claude: got %v", err)
	}
	if _, err := svc.Remove("", "unknown", false); err == nil || err.Error() != "unknown backend 'unknown'" {
		t.Fatalf("removing unknown backend: got %v", err)
	}
	if _, err := svc.Remove("", req.Name, false); err != nil {
		t.Fatal(err)
	}
	view, err = svc.List("")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := find(view, req.Name); ok {
		t.Fatalf("%s still listed after removal", req.Name)
	}
}
