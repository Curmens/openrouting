package usage

import (
	"reflect"
	"testing"

	"openrouting/internal/ojson"
)

func TestDaily(t *testing.T) {
	const first, middle, last = "2026-12-11", "2026-12-12", "2026-12-13"
	records := []Record{
		{Date: first, Account: "one", Tool: "claude", Model: "sonnet", Project: "repo", Session: "s1", Tokens: Tokens{Input: 10, CacheWrite: 2, Output: 3}},
		{Date: first, Account: "two", Tool: "codex", Session: "s1", Tokens: Tokens{Input: 4, CacheRead: 20, Output: 1}},
		{Date: first, Account: "one", Tool: "claude", Model: "sonnet", Project: "repo", Session: "s1", Tokens: Tokens{Input: 2}},
		{Date: last, Account: "two", Tool: "codex", Tokens: Tokens{Output: 7}},
		{Date: "2026-12-14", Tokens: Tokens{Input: 100}},
	}
	runs := map[string]LedgerDay{first: {Runs: 2, Tokens: 100}}
	days, err := Daily(records, runs, first, last, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Day{
		{
			Date: first, Tokens: Tokens{Input: 16, CacheWrite: 2, CacheRead: 20, Output: 4},
			Total: 42, Messages: 3, Sessions: 2,
			ByAccount:     map[string]int64{"one": 17, "two": 25},
			ByModel:       map[string]int64{"sonnet": 17, "unknown": 25},
			ByProject:     map[string]int64{"repo": 17, "unknown": 25},
			OpenrouteRuns: 2, OpenrouteTokens: 100,
		},
		{Date: middle, ByAccount: map[string]int64{}, ByModel: map[string]int64{}, ByProject: map[string]int64{}},
		{
			Date: last, Tokens: Tokens{Output: 7}, Total: 7, Messages: 1,
			ByAccount: map[string]int64{"two": 7}, ByModel: map[string]int64{"unknown": 7}, ByProject: map[string]int64{"unknown": 7},
		},
	}
	if !reflect.DeepEqual(days, want) {
		t.Fatalf("Daily() = %+v, want %+v", days, want)
	}

	for _, tc := range []struct {
		name     string
		filter   Filter
		total    int64
		messages int
	}{
		{"account", Filter{Accounts: []string{"one"}}, 17, 2},
		{"tool", Filter{Tools: []string{"codex"}}, 25, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			days, err := Daily(records, runs, first, first, tc.filter)
			if err != nil || len(days) != 1 {
				t.Fatalf("Daily() = %+v, %v; want one day", days, err)
			}
			d := days[0]
			if d.Total != tc.total || d.Messages != tc.messages || d.Sessions != 1 || d.OpenrouteRuns != 2 || d.OpenrouteTokens != 100 {
				t.Errorf("filtered day = %+v, want %d tokens, %d messages, one session and unchanged ledger totals", d, tc.total, tc.messages)
			}
		})
	}
}

func TestDailyDates(t *testing.T) {
	for _, bounds := range [][2]string{
		{"bad", "2028-03-01"},
		{"2028-02-28", "2028-02-30"},
		{"2028-03-01", "2028-02-28"},
	} {
		if _, err := Daily(nil, nil, bounds[0], bounds[1], Filter{}); err == nil {
			t.Errorf("Daily(%q, %q) succeeded, want an error", bounds[0], bounds[1])
		}
	}
	days, err := Daily(nil, nil, "2028-02-28", "2028-03-01", Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var dates []string
	for _, day := range days {
		dates = append(dates, day.Date)
	}
	if want := []string{"2028-02-28", "2028-02-29", "2028-03-01"}; !reflect.DeepEqual(dates, want) {
		t.Errorf("dates = %v, want %v", dates, want)
	}
}

func TestSummarize(t *testing.T) {
	days := []Day{
		{Date: "2026-12-01", Total: 10},
		{Date: "2026-12-02", Total: 3},
		{Date: "2026-12-03"},
		{Date: "2026-12-04", Total: 10, Tokens: Tokens{CacheRead: 2}},
		{Date: "2026-12-05", Total: 6},
		{Date: "2026-12-06", Total: 4, Tokens: Tokens{CacheRead: 4}},
		{Date: "2026-12-07"},
	}
	if got, want := Summarize(days, false), (Summary{Total: 33, ActiveDays: 5, BusiestDate: "2026-12-01", BusiestTotal: 10, CurrentStreak: 3, LongestStreak: 3}); got != want {
		t.Errorf("Summarize() = %+v, want %+v", got, want)
	}
	if got, want := Summarize(days, true), (Summary{Total: 27, ActiveDays: 4, BusiestDate: "2026-12-01", BusiestTotal: 10, LongestStreak: 2}); got != want {
		t.Errorf("Summarize() without cache reads = %+v, want %+v", got, want)
	}
	if got := Summarize(days[5:], true); got != (Summary{}) {
		t.Errorf("Summarize() with no active days = %+v, want zero summary", got)
	}
}

func TestLedgerDays(t *testing.T) {
	var runs []*ojson.Object
	for _, line := range []string{
		`{"time":"2026-12-11T10:20:09","tokens":{"total":40729,"input":100}}`,
		`{"time":"2026-12-11T23:20:09-08:00","tokens":{"input":100,"cache_write":5,"cache_read":900,"output":7,"cost_usd":0.004}}`,
		`{"time":"2026-12-12","tokens":{"input":12}}`,
		`{"time":"2026-12-13","tokens":{"total":0,"output":7}}`,
		`{"time":"bad","tokens":{"total":100}}`,
		`{"time":"2026-02-30T10:20:09","tokens":{"total":100}}`,
	} {
		v, err := ojson.Decode([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, v.(*ojson.Object))
	}
	want := map[string]LedgerDay{
		"2026-12-11": {Runs: 2, Tokens: 41741},
		"2026-12-12": {Runs: 1, Tokens: 12},
		"2026-12-13": {Runs: 1},
	}
	if got := ledgerDays(runs); !reflect.DeepEqual(got, want) {
		t.Errorf("ledgerDays() = %+v, want %+v", got, want)
	}
}
