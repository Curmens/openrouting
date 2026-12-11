package tui

// The History tab: this project's routed runs (its runs.jsonl) with the same
// totals as `openroute stats`, and its memory notes (`openroute remember`).

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"openrouting/internal/ledger"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
)

// shownNotes is how many of the newest memory notes the tab lists.
const shownNotes = 5

func (m *Model) reloadHistory() {
	m.runs, m.notes = nil, nil
	if m.project == nil {
		return
	}
	m.runs = ledger.Load([]string{m.project.RunsPath()})
	if text, err := projects.ReadText(m.project.MemoryPath()); err == nil {
		for _, l := range strings.Split(text, "\n") {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, "- ") {
				m.notes = append(m.notes, l)
			}
		}
	}
	m.histSel = clamp(m.histSel, len(m.runs))
}

func (m *Model) historyKey(key string) tea.Cmd {
	switch key {
	case "up", "k":
		m.histSel = clamp(m.histSel-1, len(m.runs))
	case "down", "j":
		m.histSel = clamp(m.histSel+1, len(m.runs))
	case "n":
		var note string
		return m.openForm(huh.NewForm(huh.NewGroup(huh.NewInput().
			Title("Note for this project's memory").
			Description("Kept in memory.md; the newest notes go with every brief in this project.").
			Value(&note))), func() tea.Cmd {
			if strings.TrimSpace(note) == "" {
				m.say(false, "no note added")
				return nil
			}
			p, err := projects.Resolve(m.opts.Cwd, true)
			if err == nil {
				_, err = projects.Remember(p, note)
			}
			if err != nil {
				m.say(true, "%v", err)
				return nil
			}
			m.reloadHistory()
			m.say(false, "noted")
			return nil
		})
	}
	return nil
}

// newest returns the runs newest first.
func (m *Model) newest() []*ojson.Object {
	out := make([]*ojson.Object, len(m.runs))
	for i, r := range m.runs {
		out[len(m.runs)-1-i] = r
	}
	return out
}

func shortTime(s string) string {
	// 2026-12-10T21:59:03 -> 12-10 21:59
	if len(s) >= 16 && s[10] == 'T' {
		return s[5:10] + " " + s[11:16]
	}
	return s
}

func orDash(v any) string {
	if v == nil {
		return "-"
	}
	if s := ojson.Str(v); s != "" {
		return s
	}
	return "-"
}

func (m *Model) viewHistory() string {
	var b strings.Builder
	if len(m.runs) == 0 {
		b.WriteString("No routed runs yet in this project.\n")
		b.WriteString(sDim.Render("Runs from the Run tab or `openroute run` show up here.") + "\n")
	} else {
		groups, fallbacks := ledger.Summarize(m.runs)
		b.WriteString(sBold.Render(plural(len(m.runs), "run")) + sDim.Render(fmt.Sprintf("  %d used a fallback", fallbacks)) + "\n")
		var rows [][]string
		for _, g := range groups {
			tok := g.TokenText()
			if tok == "" {
				tok = "-"
			}
			rows = append(rows, []string{ojson.Str(g.Backend), ojson.Str(g.Kind), fmt.Sprint(g.Runs), fmt.Sprint(g.Done),
				fmt.Sprintf("%.1f", g.Seconds/60), tok})
		}
		b.WriteString(table([]string{"BACKEND", "KIND", "RUNS", "DONE", "MINUTES", "TOKENS"}, rows, -1, nil))

		// A window of recent runs around the selection that fits the screen.
		room := m.height - 14 - len(groups) - min(len(m.notes), shownNotes)
		if room < 3 {
			room = 3
		}
		runs := m.newest()
		first := 0
		if m.histSel >= room {
			first = m.histSel - room + 1
		}
		last := min(first+room, len(runs))
		rows = nil
		var ok []bool
		for _, r := range runs[first:last] {
			result := ojson.Str(r.Val("outcome"))
			if r.Val("status") != nil {
				result = ojson.Str(r.Val("status"))
			}
			var fb []string
			for _, f := range r.List("fallbacks") {
				fb = append(fb, ojson.Str(f))
			}
			secs, _ := ledger.Number(r.Val("seconds"))
			rows = append(rows, []string{shortTime(ojson.Str(r.Val("time"))), orDash(r.Val("kind")), orDash(r.Val("backend")),
				orDash(r.Val("model")), result, orDash(r.Val("exit")), fmt.Sprintf("%.1f", secs), strings.Join(fb, " ")})
			ok = append(ok, r.Val("status") == "DONE")
		}
		b.WriteString("\n" + sBold.Render("Recent runs") + sDim.Render(fmt.Sprintf("  %d-%d of %d, newest first", first+1, last, len(runs))) + "\n")
		color := func(r, c int, s string) string {
			if c == 4 {
				if ok[r] {
					return sGood.Render(s)
				}
				return sWarn.Render(s)
			}
			return s
		}
		b.WriteString(table([]string{"TIME", "KIND", "BACKEND", "MODEL", "RESULT", "EXIT", "SECS", "FALLBACKS"}, rows, m.histSel-first, color))
		if m.histSel < len(runs) {
			r := runs[m.histSel]
			detail := fmt.Sprintf("brief %s bytes · prompt %s bytes", orDash(r.Val("brief_bytes")), orDash(r.Val("prompt_bytes")))
			if t := r.Obj("tokens"); t != nil && t.Len() > 0 {
				g := ledger.Group{Tokens: map[string]float64{}}
				for _, k := range t.Keys() {
					if v, ok := ledger.Number(t.Val(k)); ok {
						g.TokenNames = append(g.TokenNames, k)
						g.Tokens[k] = v
					}
				}
				detail += " · " + g.TokenText()
			}
			b.WriteString(sDim.Render("  "+detail) + "\n")
		}
	}

	b.WriteString("\n" + sBold.Render("Memory notes") + sDim.Render("  n to add one") + "\n")
	if len(m.notes) == 0 {
		b.WriteString(sDim.Render("  none yet") + "\n")
	}
	for _, n := range m.notes[max(0, len(m.notes)-shownNotes):] {
		b.WriteString("  " + n + "\n")
	}
	if len(m.notes) > shownNotes {
		b.WriteString(sDim.Render(fmt.Sprintf("  (%d older in %s)", len(m.notes)-shownNotes, tildePath(m.project.MemoryPath()))) + "\n")
	}
	return b.String()
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
