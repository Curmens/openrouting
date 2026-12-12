package main

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"openrouting/internal/ledger"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
)

type RunInfo struct {
	ProjectID, ProjectName, Time, Kind, Backend, Model, Outcome, Status string
	Exit                                                                int
	Seconds                                                             float64
	TokenTotal                                                          int64
	TokenText                                                           string
	Fallbacks                                                           []string
}

type HistoryService struct{ dir func() string }

func (h *HistoryService) projectsDir() string {
	if h.dir != nil {
		return h.dir()
	}
	return projects.Dir()
}

func (h *HistoryService) Runs(projectID string) []RunInfo {
	base := h.projectsDir()
	entries, _ := os.ReadDir(base)
	runs := []RunInfo{}
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || (projectID != "" && id != projectID) {
			continue
		}
		p := projects.Project{ID: id, Dir: filepath.Join(base, id)}
		p.Name = historyProjectName(p.Dir, id)
		for _, row := range ledger.Load([]string{p.RunsPath()}) {
			exit, _ := ojson.Int(row.Val("exit"))
			seconds, _ := ledger.Number(row.Val("seconds"))
			total, text := historyTokens(row.Obj("tokens"))
			fallbacks := make([]string, 0, len(row.List("fallbacks")))
			for _, value := range row.List("fallbacks") {
				if fallback, ok := value.(string); ok {
					fallbacks = append(fallbacks, fallback)
				}
			}
			runs = append(runs, RunInfo{
				ProjectID: id, ProjectName: p.Name, Time: row.Str("time"), Kind: row.Str("kind"),
				Backend: row.Str("backend"), Model: row.Str("model"), Outcome: row.Str("outcome"), Status: row.Str("status"),
				Exit: int(exit), Seconds: seconds, TokenTotal: total, TokenText: text, Fallbacks: fallbacks,
			})
		}
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].Time > runs[j].Time })
	return runs
}

func historyTokens(tokens *ojson.Object) (int64, string) {
	if tokens == nil {
		return 0, ""
	}
	if total, ok := ojson.Int(tokens.Val("total")); ok {
		return total, formatHistoryCount(total) + " tokens"
	}
	var total int64
	var parts []string
	for _, part := range []struct{ key, label string }{
		{"input", "in"}, {"cache_read", "cache read"}, {"cache_write", "cache write"}, {"output", "out"},
	} {
		if n, ok := ojson.Int(tokens.Val(part.key)); ok {
			total += n
			parts = append(parts, formatHistoryCount(n)+" "+part.label)
		}
	}
	if cost, ok := ledger.Number(tokens.Val("cost_usd")); ok {
		parts = append(parts, "$"+strconv.FormatFloat(cost, 'f', -1, 64))
	}
	return total, strings.Join(parts, " \u00b7 ")
}

func formatHistoryCount(n int64) string {
	digits := strconv.FormatInt(n, 10)
	start := 0
	if digits[0] == '-' {
		start = 1
	}
	for i := len(digits) - 3; i > start; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

func (h *HistoryService) Notes(projectID string) ([]string, error) {
	notes := []string{}
	p := h.historyProject(projectID)
	if p == nil {
		return notes, nil
	}
	text, err := projects.ReadText(p.MemoryPath())
	if os.IsNotExist(err) {
		return notes, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "- ") {
			notes = append(notes, line)
		}
	}
	return notes, nil
}

func (h *HistoryService) AddNote(projectID, note string) (string, error) {
	p := h.historyProject(projectID)
	if p == nil {
		return "", errors.New("unknown project")
	}
	p.Name = historyProjectName(p.Dir, p.ID)
	return projects.Remember(p, note)
}

func (h *HistoryService) historyProject(id string) *projects.Project {
	if id == "." || !filepath.IsLocal(id) || filepath.Base(id) != id {
		return nil
	}
	dir := filepath.Join(h.projectsDir(), id)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil
	}
	return &projects.Project{ID: id, Dir: dir}
}

func historyProjectName(dir, id string) string {
	data, err := os.ReadFile(filepath.Join(dir, "project.json"))
	if err == nil {
		if value, err := ojson.Decode(data); err == nil {
			if obj, ok := value.(*ojson.Object); ok && obj.Str("name") != "" {
				return obj.Str("name")
			}
		}
	}
	return id
}
