// Package cli is the openroute command line: route coding tasks to the agent
// CLIs you subscribe to (claude, codex, opencode, ...).
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"openrouting/internal/brief"
	"openrouting/internal/config"
	"openrouting/internal/configedit"
	"openrouting/internal/graph"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
	"openrouting/internal/py"
	"openrouting/internal/runner"
	"openrouting/internal/sh"
)

// Version is the openroute version.
const Version = "0.4.2"

// Stdout, Stderr and Stdin can be swapped in tests.
var (
	Stdout io.Writer = os.Stdout
	Stderr io.Writer = os.Stderr
	Stdin  *os.File  = os.Stdin
)

func out(format string, a ...any) { fmt.Fprintf(Stdout, format+"\n", a...) }
func errf(format string, a ...any) {
	fmt.Fprintf(Stderr, "openroute: "+format+"\n", a...)
}

// usageError is a command-line mistake: exit 2, like argparse.
type usageError struct{ cmd, msg string }

func (e *usageError) Error() string { return e.msg }

// ------------------------------------------------------------------ helpers

func intOf(v any) int64 {
	i, ok := ojson.Int(v)
	if !ok {
		if f, ok := ojson.Float(v); ok {
			return int64(f)
		}
	}
	return i
}

func which(name string) string {
	exe, err := exec.LookPath(name)
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return ""
	}
	return exe
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func routeString(route []*ojson.Object) string {
	parts := make([]string, 0, len(route))
	for _, s := range route {
		p := ojson.Str(s.Val("backend"))
		if detail := runner.StepDetail(s); detail != "" {
			p += "(" + detail + ")"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " -> ")
}

func routeOf(kind *ojson.Object) []*ojson.Object {
	var route []*ojson.Object
	for _, s := range kind.List("route") {
		if o, ok := s.(*ojson.Object); ok {
			route = append(route, o)
		}
	}
	return route
}

func projectAndConfig(cwd string, create bool) (*projects.Project, *ojson.Object, error) {
	p, err := projects.Resolve(cwd, create)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := config.Load(p.ConfigPath())
	if err != nil {
		return nil, nil, err
	}
	return p, cfg, nil
}

// ------------------------------------------------------------------ commands

func cmdInit(cwd string, force bool) (int, error) {
	path := config.GlobalPath()
	if exists(path) && !force {
		out("%s already exists (use --force to overwrite)", path)
	} else {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return 1, err
		}
		backup, err := configedit.Backup(path)
		if err != nil {
			return 1, err
		}
		if err := os.WriteFile(path, []byte(ojson.MarshalIndent(config.Starter())+"\n"), 0o644); err != nil {
			return 1, err
		}
		out("wrote %s", path)
		if backup != "" {
			out("the old file is kept as %s", backup)
		}
	}
	p, err := projects.Resolve(cwd, true)
	if err != nil {
		return 1, err
	}
	out("project: %s  (%s)", p.ID, p.Dir)
	out("next: `openroute doctor` to check the backends, then edit %s with this project's stack and commands", p.KnowledgePath())
	return 0, nil
}

func version(exe string) string {
	res, err := sh.Run([]string{exe, "--version"}, "", nil, 20*time.Second)
	if err != nil {
		return "(no version)"
	}
	text := res.Stdout
	if text == "" {
		text = res.Stderr
	}
	lines := py.SplitLines(py.Strip(text))
	if len(lines) == 0 {
		return "(no version)"
	}
	r := []rune(lines[0])
	if len(r) > 80 {
		r = r[:80]
	}
	return string(r)
}

func cmdDoctor(cwd string) (int, error) {
	ok := true
	out("openroute %s   home: %s", Version, config.Home())
	p, cfg, err := projectAndConfig(cwd, false)
	if err != nil {
		var ce *config.Error
		if errors.As(err, &ce) {
			out("[FAIL] config: %s", ce.Msg)
			return 1, nil
		}
		return 1, err
	}
	out("[ ok ] config valid (%s)", config.GlobalPath())
	out("       project: %s  root: %s", p.ID, p.Root)
	kinds, backends := cfg.Obj("kinds"), cfg.Obj("backends")
	used := map[string]bool{}
	for _, k := range kinds.Keys() {
		for _, s := range routeOf(kinds.Obj(k)) {
			used[ojson.Str(s.Val("backend"))] = true
		}
	}
	cmd0 := func(name string) string {
		b := backends.Obj(name)
		if b == nil || len(b.List("command")) == 0 {
			return ""
		}
		return ojson.Str(b.List("command")[0])
	}
	for _, name := range backends.Keys() {
		c := cmd0(name)
		exe := ""
		if c != "" {
			exe = which(c)
		}
		tag := "unused"
		if used[name] {
			tag = "used"
		}
		if exe != "" {
			out("[ ok ] backend %s (%s): %s  %s", name, tag, exe, version(exe))
		} else {
			mark := "skip"
			if used[name] {
				mark = "FAIL"
				ok = false
			}
			out("[%s] backend %s (%s): '%s' not on PATH", mark, name, tag, c)
		}
	}
	for _, kname := range kinds.Keys() {
		avail := false
		for _, s := range routeOf(kinds.Obj(kname)) {
			if c := cmd0(ojson.Str(s.Val("backend"))); c != "" && which(c) != "" {
				avail = true
				break
			}
		}
		if !avail {
			ok = false
			out("[FAIL] kind %s: no backend in its route is installed", kname)
		}
	}
	if g := cfg.Obj("graph"); g != nil && ojson.Truthy(g.Val("enabled")) {
		if which("graphify") != "" {
			out("[ ok ] graphify installed")
		} else {
			out("[skip] graphify not installed: architect briefs go without graph context (pip install graphifyy)")
		}
	}
	out("note: login and quota are only checked when a run starts; a backend that is out of quota falls back to the next one in the route.")
	if ok {
		return 0, nil
	}
	return 1, nil
}

func cmdKinds(cwd string) (int, error) {
	_, cfg, err := projectAndConfig(cwd, false)
	if err != nil {
		return 0, err
	}
	kinds := cfg.Obj("kinds")
	for _, name := range kinds.Keys() {
		k := kinds.Obj(name)
		g := ""
		if ojson.Truthy(k.Val("graph")) {
			g = " +graph"
		}
		out("%-10s %-5s %s%s", name, ojson.Str(k.Val("mode")), routeString(routeOf(k)), g)
		if ojson.Truthy(k.Val("description")) {
			out("%-10s %s", "", ojson.Str(k.Val("description")))
		}
	}
	return 0, nil
}

func cmdConfig(cwd string, defaults bool) (int, error) {
	var data *ojson.Object
	if defaults {
		data = config.Defaults()
	} else {
		_, cfg, err := projectAndConfig(cwd, false)
		if err != nil {
			return 0, err
		}
		data = cfg
	}
	out("%s", ojson.MarshalIndent(data))
	return 0, nil
}

func readBrief(arg string, given bool) (string, error) {
	if given && arg != "" && arg != "-" {
		if isFile(arg) {
			return projects.ReadText(arg)
		}
		return arg, nil
	}
	if st, err := Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		return "", &brief.Error{Msg: "no brief: pass it as an argument, a file path, or on stdin"}
	}
	data, err := io.ReadAll(Stdin)
	if err != nil {
		return "", err
	}
	return py.DecodeReplace(data), nil
}

type runArgs struct {
	kind, brief             string
	briefGiven              bool
	backend, model          *string
	ttl                     int
	dryRun, noKnow, noGraph bool
}

func cmdRun(cwd string, a runArgs) (int, error) {
	if runner.CurrentDepth() > 0 {
		errf("refusing to route from inside a routed run (OPENROUTING_DEPTH is set)")
		return runner.ExitUsage, nil
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	if real, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = real
	}
	project, cfg, err := projectAndConfig(cwd, true)
	if err != nil {
		var ce *config.Error
		if errors.As(err, &ce) {
			errf("%s", ce.Msg)
			return runner.ExitUsage, nil
		}
		return 1, err
	}
	kinds, backends := cfg.Obj("kinds"), cfg.Obj("backends")
	kind := kinds.Obj(a.kind)
	if !kinds.Has(a.kind) || kind == nil {
		errf("unknown kind '%s' (known: %s)", a.kind, strings.Join(kinds.Keys(), ", "))
		return runner.ExitUsage, nil
	}
	limits := cfg.Obj("limits")
	text, err := readBrief(a.brief, a.briefGiven)
	if err == nil {
		var warns []string
		warns, err = brief.Check(text, intOf(limits.Val("max_brief_bytes")), intOf(limits.Val("warn_brief_bytes")))
		for _, w := range warns {
			errf("warning: %s", w)
		}
	}
	if err != nil {
		var be *brief.Error
		if errors.As(err, &be) {
			errf("%s", be.Msg)
			return runner.ExitUsage, nil
		}
		return 1, err
	}

	var route []*ojson.Object
	if a.backend != nil && *a.backend != "" {
		if !backends.Has(*a.backend) {
			errf("unknown backend '%s' (known: %s)", *a.backend, strings.Join(backends.Keys(), ", "))
			return runner.ExitUsage, nil
		}
		// Keep the agent and env of the kind's own step for this backend, if it has one.
		step := ojson.NewObject()
		for _, s := range routeOf(kind) {
			if ojson.Str(s.Val("backend")) == *a.backend {
				step = ojson.Clone(s).(*ojson.Object)
				break
			}
		}
		step.Set("backend", *a.backend)
		model := step.Val("model")
		if a.model != nil {
			model = *a.model
		}
		step.Set("model", model)
		route = []*ojson.Object{step}
	} else {
		for _, s := range routeOf(kind) {
			route = append(route, ojson.Clone(s).(*ojson.Object))
		}
		if a.model != nil && *a.model != "" && len(route) > 0 {
			route[0].Set("model", *a.model)
		}
	}

	knowledge := ""
	if !a.noKnow {
		knowledge = projects.KnowledgeBlock(project, intOf(limits.Val("knowledge_bytes")), int(intOf(limits.Val("memory_notes"))))
	}
	graphText := ""
	gcfg := cfg.Obj("graph")
	if ojson.Truthy(kind.Val("graph")) && gcfg != nil && ojson.Truthy(gcfg.Val("enabled")) && !a.noGraph {
		var problem string
		graphText, problem = graph.Context(graph.QuestionFromBrief(text), cwd, intOf(gcfg.Val("budget")))
		if problem != "" {
			errf("no graph context: %s", problem)
		}
	}
	mode := ojson.Str(kind.Val("mode"))
	prompt := brief.Assemble(text, mode, knowledge, graphText)

	if a.dryRun {
		out("# project: %s\n# kind: %s [%s]\n# route: %s", project.ID, a.kind, mode, routeString(route))
		out("# prompt: %d bytes\n", len(prompt))
		out("%s", prompt)
		return 0, nil
	}

	ttl := a.ttl
	if ttl == 0 {
		ttl = int(intOf(limits.Val("ttl_seconds")))
	}
	code, attempts := runner.Run(cfg, a.kind, prompt, cwd, route, ttl, nil)
	if len(attempts) > 0 {
		last := attempts[len(attempts)-1]
		output := "text"
		if b := backends.Obj(last.Backend); b != nil && b.Has("output") {
			output = ojson.Str(b.Val("output"))
		}
		if output != "text" && last.Text != "" {
			out("%s", py.RStrip(last.Text))
		}
		switch last.Outcome {
		case "timeout", "no_status", "missing", "unavailable", "failed":
			if last.Reason != "" {
				errf("%s", last.Reason)
			}
		case "done":
			var tok []string
			if last.Tokens != nil {
				for _, k := range last.Tokens.Keys() {
					tok = append(tok, k+"="+ojson.Str(last.Tokens.Val(k)))
				}
			}
			msg := fmt.Sprintf("%s finished: STATUS %s in %ss", last.Backend, last.Status, py.FloatRepr(last.Seconds))
			if len(tok) > 0 {
				msg += " (" + strings.Join(tok, ", ") + ")"
			}
			errf("%s", msg)
		}
	}
	entry := runner.LedgerEntry(a.kind, attempts, len(text), len(prompt), code)
	f, err := os.OpenFile(project.RunsPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		_, err = f.WriteString(ojson.Marshal(entry) + "\n")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		errf("could not write the run ledger: %v", err)
	}
	return code, nil
}

func loadRuns(paths []string) []*ojson.Object {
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

type group struct {
	b, k       any
	runs, done int
	seconds    float64
	tokNames   []string
	tokens     map[string]float64
}

func number(v any) (float64, bool) {
	if b, ok := v.(bool); ok { // Python: bool is an int
		if b {
			return 1, true
		}
		return 0, true
	}
	return ojson.Float(v)
}

func cmdStats(cwd string, all bool) (int, error) {
	var paths []string
	var scope string
	if all {
		paths, _ = filepath.Glob(filepath.Join(projects.Dir(), "*", "runs.jsonl"))
		sort.Strings(paths)
		scope = "all projects"
	} else {
		p, err := projects.Resolve(cwd, false)
		if err != nil {
			return 1, err
		}
		paths = []string{p.RunsPath()}
		scope = p.ID
	}
	runs := loadRuns(paths)
	if len(runs) == 0 {
		out("no routed runs yet (%s)", scope)
		return 0, nil
	}
	index := map[string]*group{}
	var groups []*group
	fallbacks := 0
	for _, r := range runs {
		b, k := r.Val("backend"), r.Val("kind")
		key := ojson.Repr(b) + "\x00" + ojson.Repr(k)
		g := index[key]
		if g == nil {
			g = &group{b: b, k: k, tokens: map[string]float64{}}
			index[key] = g
			groups = append(groups, g)
		}
		g.runs++
		if r.Val("status") == "DONE" {
			g.done++
		}
		if s, ok := number(r.Val("seconds")); ok {
			g.seconds += s
		}
		if t := r.Obj("tokens"); t != nil {
			for _, n := range t.Keys() {
				if v, ok := number(t.Val(n)); ok {
					if _, seen := g.tokens[n]; !seen {
						g.tokNames = append(g.tokNames, n)
					}
					g.tokens[n] += v
				}
			}
		}
		if ojson.Truthy(r.Val("fallbacks")) {
			fallbacks++
		}
	}
	out("%d runs (%s); %d used a fallback", len(runs), scope, fallbacks)
	out("%-10s %-10s %5s %5s %8s  tokens", "backend", "kind", "runs", "DONE", "minutes")
	sort.SliceStable(groups, func(i, j int) bool {
		bi, bj := ojson.Str(groups[i].b), ojson.Str(groups[j].b)
		if bi != bj {
			return bi < bj
		}
		return ojson.Str(groups[i].k) < ojson.Str(groups[j].k)
	})
	for _, g := range groups {
		var tok []string
		for _, n := range g.tokNames {
			v := g.tokens[n]
			if n == "cost_usd" {
				tok = append(tok, n+"="+py.FloatRepr(py.Round(v, 2)))
			} else {
				tok = append(tok, n+"="+strconv.FormatInt(int64(v), 10))
			}
		}
		out("%-10s %-10s %5d %5d %8.1f  %s", ojson.Str(g.b), ojson.Str(g.k), g.runs, g.done, g.seconds/60, strings.Join(tok, ", "))
	}
	return 0, nil
}

func cmdProject(cwd, action string) (int, error) {
	if action == "list" {
		items := projects.List()
		if len(items) == 0 {
			out("no projects yet")
		}
		for _, meta := range items {
			where := ""
			if ojson.Truthy(meta.Val("remote")) {
				where = ojson.Str(meta.Val("remote"))
			} else if roots := meta.List("roots"); len(roots) > 0 {
				where = ojson.Str(roots[0])
			}
			out("%-45s %s", ojson.Str(meta.Val("id")), where)
		}
		return 0, nil
	}
	p, err := projects.Resolve(cwd, true)
	if err != nil {
		return 1, err
	}
	if action == "path" {
		out("%s", p.Dir)
		return 0, nil
	}
	remote := p.Remote
	if remote == "" {
		remote = "-"
	}
	none := ""
	if !exists(p.ConfigPath()) {
		none = " (none)"
	}
	out("id:        %s\nname:      %s\nroot:      %s", p.ID, p.Name, p.Root)
	out("remote:    %s\nfolder:    %s", remote, p.Dir)
	out("knowledge: %s\nmemory:    %s", p.KnowledgePath(), p.MemoryPath())
	out("config:    %s%s", p.ConfigPath(), none)
	return 0, nil
}

func cmdRemember(cwd string, text []string) (int, error) {
	p, err := projects.Resolve(cwd, true)
	if err != nil {
		return 1, err
	}
	line, err := projects.Remember(p, strings.Join(text, " "))
	if err != nil {
		errf("%v", err)
		return runner.ExitUsage, nil
	}
	out("%s: %s", p.ID, line)
	return 0, nil
}

func cmdKnowledge(cwd string) (int, error) {
	p, cfg, err := projectAndConfig(cwd, true)
	if err != nil {
		return 0, err
	}
	lim := cfg.Obj("limits")
	text := projects.KnowledgeBlock(p, intOf(lim.Val("knowledge_bytes")), int(intOf(lim.Val("memory_notes"))))
	if text == "" {
		text = fmt.Sprintf("(no project knowledge yet: edit %s or use `openroute remember`)", p.KnowledgePath())
	}
	out("%s", text)
	return 0, nil
}

// Instructions is the routing guide printed for CLAUDE.md / AGENTS.md.
const Instructions = "## Routing tasks with openroute\n" +
	"\n" +
	"Hand self-contained work to other agent CLIs with `openroute`, run from the project directory.\n" +
	"It picks the backend by task kind and falls back to the next one when a backend is missing or out of quota.\n" +
	"`openroute kinds` lists the kinds and routes on this machine.\n" +
	"\n" +
	"| Kind | Use for | Mode |\n" +
	"|---|---|---|\n" +
	"{rows}\n" +
	"\n" +
	"Brief format (the routed agent sees none of this conversation; briefs without the first four lines are refused):\n" +
	"```\n" +
	"Task: one clear goal\n" +
	"Done when: observable exit condition, e.g. \"pytest tests/test_api.py passes\"\n" +
	"Budget: e.g. \"at most 3 fix attempts; read at most 5 files\"\n" +
	"Evidence required: e.g. test output, the final diff, file:line citations\n" +
	"Context: only what this step needs: file:line pointers, exact signatures, the error or diff\n" +
	"```\n" +
	"Pass it on stdin with a quoted heredoc: `openroute run code <<'BRIEF'` ... `BRIEF`.\n" +
	"\n" +
	"- Keep briefs under {warn} bytes (refused above {max}). Split large work into several briefs.\n" +
	"- Project knowledge for this repo is added automatically. Record durable facts with\n" +
	"  `openroute remember \"...\"`; never put another project's details in a brief.\n" +
	"- Each run ends with `STATUS: DONE | BLOCKED | BUDGET_EXHAUSTED`. Exit codes: 0 done, 2 bad brief,\n" +
	"  3 no STATUS report, 4 no backend available, 124 time limit ({ttl}s; set `--ttl` lower for small tasks).\n" +
	"- Read-only kinds cannot run git: put the diff in Context.\n" +
	"- After a write run, check `git diff` and run the tests yourself before reporting it done; treat review and\n" +
	"  architecture output as advice to verify.\n" +
	"- Keep commits, pushes, secrets and deployments for yourself; routed agents are told not to do them.\n"

func cmdInstructions(cwd string) (int, error) {
	_, cfg, err := projectAndConfig(cwd, false)
	if err != nil {
		return 0, err
	}
	kinds := cfg.Obj("kinds")
	var rows []string
	for _, n := range kinds.Keys() {
		k := kinds.Obj(n)
		desc := ""
		if k.Has("description") {
			desc = ojson.Str(k.Val("description"))
		}
		rows = append(rows, fmt.Sprintf("| `openroute run %s` | %s | %s |", n, desc, ojson.Str(k.Val("mode"))))
	}
	lim := cfg.Obj("limits")
	text := strings.NewReplacer(
		"{rows}", strings.Join(rows, "\n"),
		"{warn}", ojson.Str(lim.Val("warn_brief_bytes")),
		"{max}", ojson.Str(lim.Val("max_brief_bytes")),
		"{ttl}", ojson.Str(lim.Val("ttl_seconds")),
	).Replace(Instructions)
	fmt.Fprint(Stdout, text)
	return 0, nil
}
