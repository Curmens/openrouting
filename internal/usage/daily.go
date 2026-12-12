package usage

import (
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"openrouting/internal/ledger"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
)

// LedgerDay is the openroute runs recorded on one day.
type LedgerDay struct {
	Runs   int
	Tokens int64
}

// LedgerDays reads every project's runs.jsonl and totals the runs by date.
func LedgerDays() map[string]LedgerDay {
	paths, _ := filepath.Glob(filepath.Join(projects.Dir(), "*", "runs.jsonl"))
	return ledgerDays(ledger.Load(paths))
}

func ledgerDays(runs []*ojson.Object) map[string]LedgerDay {
	days := make(map[string]LedgerDay)
	for _, run := range runs {
		date := run.Str("time")
		if len(date) < len(time.DateOnly) {
			continue
		}
		date = date[:len(time.DateOnly)]
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			continue
		}

		tokens := run.Obj("tokens")
		var total float64
		if v, present := tokens.Get("total"); present {
			total, _ = ledger.Number(v)
		} else {
			for _, part := range [...]string{"input", "cache_write", "cache_read", "output"} {
				n, _ := ledger.Number(tokens.Val(part))
				total += n
			}
		}
		day := days[date]
		day.Runs++
		day.Tokens += int64(total)
		days[date] = day
	}
	return days
}

// Filter limits the records counted; empty slices mean everything.
type Filter struct{ Accounts, Tools []string }

// Day is one calendar day of usage.
type Day struct {
	Date string
	Tokens
	Total           int64
	Messages        int // records counted
	Sessions        int // distinct non-empty sessions per tool
	ByAccount       map[string]int64
	ByModel         map[string]int64
	ByProject       map[string]int64
	OpenrouteRuns   int
	OpenrouteTokens int64
}

// Daily returns one Day for every date from through to, inclusive and in order.
func Daily(records []Record, runs map[string]LedgerDay, from, to string, f Filter) ([]Day, error) {
	start, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return nil, fmt.Errorf("invalid from date: %w", err)
	}
	end, err := time.Parse(time.DateOnly, to)
	if err != nil {
		return nil, fmt.Errorf("invalid to date: %w", err)
	}
	if start.After(end) {
		return nil, fmt.Errorf("from date %s is after to date %s", from, to)
	}

	var days []Day
	index := make(map[string]int)
	for t := start; !t.After(end); t = t.AddDate(0, 0, 1) {
		date := t.Format(time.DateOnly)
		run := runs[date]
		index[date] = len(days)
		days = append(days, Day{
			Date:            date,
			ByAccount:       make(map[string]int64),
			ByModel:         make(map[string]int64),
			ByProject:       make(map[string]int64),
			OpenrouteRuns:   run.Runs,
			OpenrouteTokens: run.Tokens,
		})
	}
	seen := make(map[struct{ date, tool, session string }]bool)
	for _, r := range records {
		i, ok := index[r.Date]
		if !ok || (len(f.Accounts) > 0 && !slices.Contains(f.Accounts, r.Account)) ||
			(len(f.Tools) > 0 && !slices.Contains(f.Tools, r.Tool)) {
			continue
		}
		d := &days[i]
		d.Tokens.Add(r.Tokens)
		total := r.Tokens.Total()
		d.Total += total
		d.Messages++
		if r.Session != "" {
			key := struct{ date, tool, session string }{r.Date, r.Tool, r.Session}
			if !seen[key] {
				d.Sessions++
				seen[key] = true
			}
		}
		model, project := r.Model, r.Project
		if model == "" {
			model = "unknown"
		}
		if project == "" {
			project = "unknown"
		}
		d.ByAccount[r.Account] += total
		d.ByModel[model] += total
		d.ByProject[project] += total
	}
	return days, nil
}

// Summary describes a range of days.
type Summary struct {
	Total                        int64
	ActiveDays                   int
	BusiestDate                  string
	BusiestTotal                 int64
	CurrentStreak, LongestStreak int
}

// Summarize totals a range of days in date order, optionally excluding cache reads.
func Summarize(days []Day, withoutCacheReads bool) Summary {
	var s Summary
	for i, d := range days {
		total := d.Total
		if withoutCacheReads {
			total -= d.CacheRead
		}
		s.Total += total
		if total <= 0 {
			// An inactive last day does not break the previous day's streak.
			if i != len(days)-1 {
				s.CurrentStreak = 0
			}
			continue
		}
		s.ActiveDays++
		s.CurrentStreak++
		s.LongestStreak = max(s.LongestStreak, s.CurrentStreak)
		if total > s.BusiestTotal || (total == s.BusiestTotal && d.Date < s.BusiestDate) {
			s.BusiestDate, s.BusiestTotal = d.Date, total
		}
	}
	return s
}
