package usage

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func writeUsageFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSourceFiles(t *testing.T) {
	dir := t.TempDir()
	s := Source{Tool: "claude", Dir: dir}
	base := filepath.Join(dir, "projects", "a")
	want := []string{filepath.Join(base, "s1.jsonl"), filepath.Join(base, "s1", "subagents", "x.jsonl")}
	for _, path := range want {
		writeUsageFixture(t, path, "")
	}
	writeUsageFixture(t, filepath.Join(base, "ignored.txt"), "")
	if got := s.Files(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Files() = %v, want %v", got, want)
	}
	s.Dir = filepath.Join(dir, "missing")
	if got := s.Files(); len(got) != 0 {
		t.Fatalf("missing source returned files: %v", got)
	}
}

func TestCacheRefresh(t *testing.T) {
	t.Setenv("OPENROUTING_HOME", t.TempDir())
	dir := t.TempDir()
	sources := []Source{{Account: "work", Tool: "claude", Dir: dir}}
	first := filepath.Join(dir, "projects", "a.jsonl")
	second := filepath.Join(dir, "projects", "b.jsonl")
	const shared = `{"type":"assistant","timestamp":"2026-12-10T22:30:00Z","message":{"id":"shared","usage":{"input_tokens":10}}}` + "\n"
	const extra = `{"type":"assistant","timestamp":"2026-12-10T22:30:00Z","message":{"id":"extra","usage":{"input_tokens":20}}}` + "\n"
	writeUsageFixture(t, first, shared)
	writeUsageFixture(t, second, shared)

	path := CachePath()
	c := OpenCache(path)
	refresh := func(want int) {
		t.Helper()
		if scanned, err := c.Refresh(sources); scanned != want || err != nil {
			t.Fatalf("Refresh() = (%d, %v), want (%d, nil)", scanned, err, want)
		}
	}
	refresh(2)
	if got := c.Records(time.UTC); len(got) != 1 || got[0].Key != "claude:shared:" || got[0].Account != "work" || got[0].Tool != "claude" {
		t.Fatalf("expected one shared record attributed to work, got %+v", got)
	}
	refresh(0)
	f, err := os.OpenFile(first, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteString(extra)
	if closeErr := f.Close(); writeErr != nil || closeErr != nil {
		t.Fatalf("append log: write error %v, close error %v", writeErr, closeErr)
	}
	refresh(1)
	want := c.Records(time.UTC)
	if len(want) != 2 || want[1].Key != "claude:extra:" {
		t.Fatalf("expected shared and appended record, got %+v", want)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	c = OpenCache(path)
	if got := c.Records(time.UTC); !reflect.DeepEqual(got, want) {
		t.Fatalf("reopened records = %+v, want %+v", got, want)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	refresh(0)
	if got := c.Records(time.UTC); !reflect.DeepEqual(got, want) {
		t.Fatalf("records after deleting a log = %+v, want %+v", got, want)
	}
	writeUsageFixture(t, path, "not JSON")
	if got := OpenCache(path); len(got.Files) != 0 || got.Version != cacheVersion {
		t.Fatalf("corrupt cache reopened as %+v", got)
	}
}

func TestCacheRecordsLocation(t *testing.T) {
	c := Cache{Files: map[string]*FileEntry{
		"log.jsonl": {Records: []Record{{Unix: time.Date(2026, 12, 10, 22, 30, 0, 0, time.UTC).Unix()}}},
	}}
	for _, tt := range []struct {
		loc  *time.Location
		date string
	}{
		{time.UTC, "2026-12-10"},
		{time.FixedZone("UTC+3", 3*60*60), "2026-12-11"},
	} {
		if got := c.Records(tt.loc); len(got) != 1 || got[0].Date != tt.date {
			t.Errorf("Records(%v) = %+v, want one record dated %s", tt.loc, got, tt.date)
		}
	}
}

func TestSources(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OPENROUTING_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	want := map[Source]bool{
		{Account: "claude", Tool: "claude", Dir: filepath.Join(dir, ".claude")}: true,
		{Account: "codex", Tool: "codex", Dir: filepath.Join(dir, ".codex")}:    true,
	}
	check := func() {
		t.Helper()
		got := Sources()
		set := make(map[Source]bool)
		for _, source := range got {
			set[source] = true
		}
		if len(got) != len(want) || !reflect.DeepEqual(set, want) {
			t.Fatalf("Sources() = %+v, want %+v", got, want)
		}
	}
	check()
	c2 := filepath.Join(dir, "c2")
	writeUsageFixture(t, filepath.Join(dir, "config.json"), fmt.Sprintf(`{"backends":{"claude-2":{"extends":"claude","env":{"CLAUDE_CONFIG_DIR":%q}}}}`, c2))
	want[Source{Account: "claude-2", Tool: "claude", Dir: c2}] = true
	check()
}
