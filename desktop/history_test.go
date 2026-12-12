package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestHistoryService(t *testing.T) {
	tmp := t.TempDir()
	for _, project := range []struct{ id, meta, runs string }{
		{"alpha", `{"name":"Alpha"}`, `{"time":"2026-12-11T10:20:09","kind":"code","backend":"codex-2","model":null,"outcome":"done","status":"DONE","exit":0,"seconds":129.7,"tokens":{"total":40729},"fallbacks":["claude:unavailable"]}
not JSON
{"time":"2026-12-10T10:20:09","kind":"review"}`},
		{"beta", `{}`, `{"time":"2026-12-12T10:20:09","tokens":{"input":100,"cache_write":5,"cache_read":900,"output":7,"cost_usd":0.004}}`},
	} {
		dir := filepath.Join(tmp, project.id)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{"project.json": project.meta, "runs.jsonl": project.runs} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	h := HistoryService{dir: func() string { return tmp }}
	want := []RunInfo{
		{
			ProjectID: "beta", ProjectName: "beta", Time: "2026-12-12T10:20:09", TokenTotal: 1012,
			TokenText: "100 in \u00b7 900 cache read \u00b7 5 cache write \u00b7 7 out \u00b7 $0.004", Fallbacks: []string{},
		},
		{
			ProjectID: "alpha", ProjectName: "Alpha", Time: "2026-12-11T10:20:09", Kind: "code", Backend: "codex-2",
			Outcome: "done", Status: "DONE", Seconds: 129.7, TokenTotal: 40729, TokenText: "40,729 tokens",
			Fallbacks: []string{"claude:unavailable"},
		},
		{
			ProjectID: "alpha", ProjectName: "Alpha", Time: "2026-12-10T10:20:09", Kind: "review", Fallbacks: []string{},
		},
	}
	if got := h.Runs(""); !reflect.DeepEqual(got, want) {
		t.Errorf("Runs(\"\") = %+v, want %+v", got, want)
	}
	if got := h.Runs("alpha"); !reflect.DeepEqual(got, want[1:]) {
		t.Errorf("Runs(\"alpha\") = %+v, want %+v", got, want[1:])
	}
	if notes, err := h.Notes("alpha"); err != nil || notes == nil || len(notes) != 0 {
		t.Fatalf("Notes before AddNote = %#v, %v; want empty slice, nil", notes, err)
	}
	line, err := h.AddNote("alpha", "Keep this note")
	if err != nil || !strings.HasPrefix(line, "- ") || !strings.HasSuffix(line, ": Keep this note") {
		t.Fatalf("AddNote = %q, %v; want dated note", line, err)
	}
	if notes, err := h.Notes("alpha"); err != nil || !reflect.DeepEqual(notes, []string{line}) {
		t.Errorf("Notes after AddNote = %#v, %v; want [%q], nil", notes, err, line)
	}
	if _, err := h.AddNote("unknown", "Do not write"); err == nil || err.Error() != "unknown project" {
		t.Errorf("AddNote on unknown ID error = %v; want unknown project", err)
	}
}
