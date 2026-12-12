package main

import (
	"cmp"
	"fmt"
	"slices"
	"sync"
	"time"

	"openrouting/internal/usage"
)

type UsageService struct {
	mu        sync.Mutex
	cachePath string
	cache     *usage.Cache
	sources   func() []usage.Source
	ledger    func() map[string]usage.LedgerDay
	now       func() time.Time
}

func NewUsageService() *UsageService {
	return &UsageService{
		cachePath: usage.CachePath(),
		sources:   usage.Sources,
		ledger:    usage.LedgerDays,
		now:       time.Now,
	}
}

type UsageQuery struct {
	From, To          string
	Accounts, Tools   []string
	WithoutCacheReads bool
}

type AccountInfo struct{ Name, Tool string }

type UsageReport struct {
	From, To         string
	Days             []usage.Day
	Summary          usage.Summary
	Accounts         []AccountInfo
	Scanned, Records int
}

func (s *UsageService) records() ([]usage.Record, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache == nil {
		s.cache = usage.OpenCache(s.cachePath)
	}
	scanned, err := s.cache.Refresh(s.sources())
	if err != nil {
		return nil, scanned, err
	}
	if scanned > 0 {
		if err := s.cache.Save(); err != nil {
			return nil, scanned, err
		}
	}
	return s.cache.Records(time.Local), scanned, nil
}

func (s *UsageService) Report(q UsageQuery) (UsageReport, error) {
	if q.To == "" {
		q.To = s.now().Local().Format(time.DateOnly)
	}
	if q.From == "" {
		end, err := time.Parse(time.DateOnly, q.To)
		if err != nil {
			return UsageReport{}, fmt.Errorf("invalid to date: %w", err)
		}
		q.From = end.AddDate(-1, 0, 1).Format(time.DateOnly)
	}

	records, scanned, err := s.records()
	if err != nil {
		return UsageReport{}, err
	}
	days, err := usage.Daily(records, s.ledger(), q.From, q.To, usage.Filter{Accounts: q.Accounts, Tools: q.Tools})
	if err != nil {
		return UsageReport{}, err
	}
	accounts := []AccountInfo{}
	seen := make(map[string]bool)
	for _, source := range s.sources() {
		if !seen[source.Account] {
			seen[source.Account] = true
			accounts = append(accounts, AccountInfo{Name: source.Account, Tool: source.Tool})
		}
	}
	return UsageReport{
		From: q.From, To: q.To,
		Days: days, Summary: usage.Summarize(days, q.WithoutCacheReads),
		Accounts: accounts, Scanned: scanned, Records: len(records),
	}, nil
}

type SessionUsage struct {
	Account, Tool, Project, Model, Session string
	Messages                               int
	Total                                  int64
	usage.Tokens
}

func (s *UsageService) DayDetail(date string, accounts, tools []string) ([]SessionUsage, error) {
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return nil, fmt.Errorf("invalid date: %w", err)
	}
	records, _, err := s.records()
	if err != nil {
		return nil, err
	}

	type sessionKey struct{ tool, session, account, project string }
	indices := make(map[sessionKey]int)
	sessions := []SessionUsage{}
	var modelTotals []map[string]int64
	for _, r := range records {
		if r.Date != date || (len(accounts) > 0 && !slices.Contains(accounts, r.Account)) ||
			(len(tools) > 0 && !slices.Contains(tools, r.Tool)) {
			continue
		}
		key := sessionKey{tool: r.Tool, session: r.Session}
		if r.Session == "" {
			key.account, key.project = r.Account, r.Project
		}
		i, ok := indices[key]
		if !ok {
			i = len(sessions)
			indices[key] = i
			sessions = append(sessions, SessionUsage{Account: r.Account, Tool: r.Tool, Project: r.Project, Session: r.Session, Model: r.Model})
			modelTotals = append(modelTotals, make(map[string]int64))
		}
		session := &sessions[i]
		session.Messages++
		session.Tokens.Add(r.Tokens)
		total := r.Tokens.Total()
		session.Total += total
		modelTotals[i][r.Model] += total
	}
	for i := range sessions {
		for model, total := range modelTotals[i] {
			best := sessions[i].Model
			if bestTotal := modelTotals[i][best]; total > bestTotal || (total == bestTotal && model < best) {
				sessions[i].Model = model
			}
		}
	}
	slices.SortStableFunc(sessions, func(a, b SessionUsage) int { return cmp.Compare(b.Total, a.Total) })
	return sessions, nil
}
