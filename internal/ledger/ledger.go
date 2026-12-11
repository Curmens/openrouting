// Package ledger reads the run ledger (each project's runs.jsonl) and totals
// it per backend and kind, for `openroute stats` and the TUI's History tab.
package ledger

import (
	"sort"
	"strconv"
	"strings"

	"openrouting/internal/ojson"
	"openrouting/internal/projects"
	"openrouting/internal/py"
)

// Load reads every JSON object line of the given files, in order. Missing
// files and lines that are not JSON objects are skipped.
func Load(paths []string) []*ojson.Object {
	var runs []*ojson.Object
	for _, p := range paths {
		text, err := projects.ReadText(p)
		if err != nil {
			continue
		}
		for _, line := range py.SplitLines(text) {
			v, err := ojson.Decode([]byte(line))
			if err != nil {
				continue
			}
			if o, ok := v.(*ojson.Object); ok {
				runs = append(runs, o)
			}
		}
	}
	return runs
}

// Group is the totals for one backend and kind.
type Group struct {
	Backend, Kind any
	Runs, Done    int
	Seconds       float64
	TokenNames    []string // in first-seen order
	Tokens        map[string]float64
}

// Number reads a ledger number; true and false count as 1 and 0, as in Python.
func Number(v any) (float64, bool) {
	if b, ok := v.(bool); ok {
		if b {
			return 1, true
		}
		return 0, true
	}
	return ojson.Float(v)
}

// Summarize totals runs per backend and kind, sorted by backend then kind,
// and counts the runs that used a fallback.
func Summarize(runs []*ojson.Object) (groups []*Group, fallbacks int) {
	index := map[string]*Group{}
	for _, r := range runs {
		b, k := r.Val("backend"), r.Val("kind")
		key := ojson.Repr(b) + "\x00" + ojson.Repr(k)
		g := index[key]
		if g == nil {
			g = &Group{Backend: b, Kind: k, Tokens: map[string]float64{}}
			index[key] = g
			groups = append(groups, g)
		}
		g.Runs++
		if r.Val("status") == "DONE" {
			g.Done++
		}
		if s, ok := Number(r.Val("seconds")); ok {
			g.Seconds += s
		}
		if t := r.Obj("tokens"); t != nil {
			for _, n := range t.Keys() {
				if v, ok := Number(t.Val(n)); ok {
					if _, seen := g.Tokens[n]; !seen {
						g.TokenNames = append(g.TokenNames, n)
					}
					g.Tokens[n] += v
				}
			}
		}
		if ojson.Truthy(r.Val("fallbacks")) {
			fallbacks++
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		bi, bj := ojson.Str(groups[i].Backend), ojson.Str(groups[j].Backend)
		if bi != bj {
			return bi < bj
		}
		return ojson.Str(groups[i].Kind) < ojson.Str(groups[j].Kind)
	})
	return groups, fallbacks
}

// TokenText is "name=value, ..." with cost_usd rounded to cents.
func (g *Group) TokenText() string {
	var tok []string
	for _, n := range g.TokenNames {
		v := g.Tokens[n]
		if n == "cost_usd" {
			tok = append(tok, n+"="+py.FloatRepr(py.Round(v, 2)))
		} else {
			tok = append(tok, n+"="+strconv.FormatInt(int64(v), 10))
		}
	}
	return strings.Join(tok, ", ")
}
