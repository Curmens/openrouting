package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"openrouting/internal/usage"
)

func TestUsageService(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "projects", "p")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.Local)
	line := fmt.Sprintf(`{"type":"assistant","timestamp":%q,"sessionId":"s1","cwd":"/x/proj","requestId":"r1","message":{"id":"m1","model":"claude-opus-5-5","usage":{"input_tokens":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":4}}}`+"\n", now.Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(project, "s.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &UsageService{
		cachePath: filepath.Join(dir, "cache.json"),
		sources: func() []usage.Source {
			return []usage.Source{{Account: "work", Tool: "claude", Dir: dir}}
		},
		ledger: func() map[string]usage.LedgerDay {
			return map[string]usage.LedgerDay{"2026-12-11": {Runs: 2, Tokens: 5}}
		},
		now: func() time.Time { return now },
	}

	report, err := s.Report(UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if report.From != "2025-12-12" || report.To != "2026-12-11" || len(report.Days) != 365 {
		t.Fatalf("report covers %s to %s with %d days", report.From, report.To, len(report.Days))
	}
	last := report.Days[len(report.Days)-1]
	if last.Date != report.To || last.Total != 10 || last.OpenrouteRuns != 2 || last.OpenrouteTokens != 5 {
		t.Fatalf("unexpected last day: %+v", last)
	}
	if report.Summary.Total != 10 || len(report.Accounts) != 1 || report.Accounts[0] != (AccountInfo{Name: "work", Tool: "claude"}) {
		t.Fatalf("unexpected summary or accounts: %+v, %+v", report.Summary, report.Accounts)
	}
	if _, err := os.Stat(s.cachePath); err != nil {
		t.Fatalf("cache after report: %v", err)
	}

	for _, tc := range []struct {
		query UsageQuery
		total int64
	}{
		{query: UsageQuery{WithoutCacheReads: true}, total: 7},
		{query: UsageQuery{Tools: []string{"codex"}}, total: 0},
	} {
		report, err := s.Report(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		if report.Summary.Total != tc.total {
			t.Errorf("summary total for %+v = %d, want %d", tc.query, report.Summary.Total, tc.total)
		}
	}

	detail, err := s.DayDetail(report.To, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail) != 1 || detail[0].Session != "s1" || detail[0].Messages != 1 || detail[0].Model != "claude-opus-5-5" || detail[0].Total != 10 {
		t.Fatalf("unexpected day detail: %+v", detail)
	}
	if _, err := s.DayDetail("bad date", nil, nil); err == nil {
		t.Fatal("DayDetail accepted an invalid date")
	}
}
