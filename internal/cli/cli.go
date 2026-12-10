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
	"openrouting/internal/graph"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
	"openrouting/internal/py"
	"openrouting/internal/runner"
	"openrouting/internal/sh"
)

// Version is the openroute version.
const Version = "0.1.0"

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
		if err := os.WriteFile(path, []byte(ojson.MarshalIndent(config.Starter())+"\n"), 0o644); err != nil {
			return 1, err
		}
		out("wrote %s", path)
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

// ------------------------------------------------------------------ parsing

var commands = map[string]struct {
	help, usage string
	bools       []string
	values      []string
}{
	"init":         {"write a starter global config and register this project", "init [--force]", []string{"--force"}, nil},
	"doctor":       {"check config, backends and graphify", "doctor", nil, nil},
	"kinds":        {"list task kinds and their routes", "kinds", nil, nil},
	"config":       {"print the effective config for this project", "config [--defaults]", []string{"--defaults"}, nil},
	"run":          {"route a brief to a backend", "run [--backend BACKEND] [--model MODEL] [--ttl TTL] [--dry-run] [--no-knowledge] [--no-graph] kind [brief]", []string{"--dry-run", "--no-knowledge", "--no-graph"}, []string{"--backend", "--model", "--ttl"}},
	"stats":        {"runs, outcomes and tokens per backend", "stats [--all]", []string{"--all"}, nil},
	"project":      {"show this project's id and knowledge folder", "project [{show,path,list}]", nil, nil},
	"remember":     {"add a dated note to this project's memory", "remember text [text ...]", nil, nil},
	"knowledge":    {"print the knowledge block sent with briefs", "knowledge", nil, nil},
	"instructions": {"print routing instructions for CLAUDE.md / AGENTS.md", "instructions", nil, nil},
}

var commandOrder = []string{"init", "doctor", "kinds", "config", "run", "stats", "project", "remember", "knowledge", "instructions"}

const mainUsage = "usage: openroute [-h] [--version] [-C CWD] {init,doctor,kinds,config,run,stats,project,remember,knowledge,instructions} ..."

func mainHelp() string {
	var b strings.Builder
	b.WriteString(mainUsage + "\n\nopenroute: route coding tasks to the agent CLIs you subscribe to (claude, codex, opencode, ...).\n\n")
	b.WriteString("options:\n  -h, --help         show this help message and exit\n  --version          show program's version number and exit\n  -C, --cwd CWD      project directory (default: current)\n\ncommands:\n")
	for _, c := range commandOrder {
		fmt.Fprintf(&b, "  %-14s %s\n", c, commands[c].help)
	}
	return b.String()
}

// matchLong resolves an exact or unique-prefix long option, like argparse.
func matchLong(opt string, known []string) (string, error) {
	var hits []string
	for _, k := range known {
		if k == opt {
			return k, nil
		}
		if strings.HasPrefix(k, opt) {
			hits = append(hits, k)
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	if len(hits) > 1 {
		return "", fmt.Errorf("ambiguous option: %s could match %s", opt, strings.Join(hits, ", "))
	}
	return "", fmt.Errorf("unrecognized arguments: %s", opt)
}

type parsed struct {
	bools  map[string]bool
	values map[string]*string
	pos    []string
	help   bool
}

func parseCommand(name string, args []string) (*parsed, error) {
	spec := commands[name]
	known := append(append([]string{"--help"}, spec.bools...), spec.values...)
	p := &parsed{bools: map[string]bool{}, values: map[string]*string{}}
	onlyPos := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if onlyPos || a == "-" || !strings.HasPrefix(a, "-") || isNegNumber(a) {
			p.pos = append(p.pos, a)
			continue
		}
		if a == "--" {
			onlyPos = true
			continue
		}
		if a == "-h" {
			p.help = true
			continue
		}
		if !strings.HasPrefix(a, "--") {
			return nil, fmt.Errorf("unrecognized arguments: %s", a)
		}
		opt, val, hasVal := strings.Cut(a, "=")
		full, err := matchLong(opt, known)
		if err != nil {
			return nil, err
		}
		switch {
		case full == "--help":
			p.help = true
		case contains(spec.values, full):
			if !hasVal {
				if i+1 >= len(args) || (strings.HasPrefix(args[i+1], "-") && args[i+1] != "-" && !isNegNumber(args[i+1])) {
					return nil, fmt.Errorf("argument %s: expected one argument", full)
				}
				i++
				val = args[i]
			}
			v := val
			p.values[full] = &v
		default:
			if hasVal {
				return nil, fmt.Errorf("argument %s: ignored explicit argument '%s'", full, val)
			}
			p.bools[full] = true
		}
	}
	return p, nil
}

func isNegNumber(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return strings.HasPrefix(s, "-") && err == nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func parseInt(s string) (int, bool) {
	s = strings.ReplaceAll(py.Strip(s), "_", "")
	n, err := strconv.Atoi(s)
	return n, err == nil
}

func dispatch(cwd, name string, p *parsed) (int, error) {
	use := func(msg string) (int, error) { return 0, &usageError{name, msg} }
	switch name {
	case "init":
		if len(p.pos) > 0 {
			return use("unrecognized arguments: " + strings.Join(p.pos, " "))
		}
		return cmdInit(cwd, p.bools["--force"])
	case "doctor", "kinds", "knowledge", "instructions":
		if len(p.pos) > 0 {
			return use("unrecognized arguments: " + strings.Join(p.pos, " "))
		}
		switch name {
		case "doctor":
			return cmdDoctor(cwd)
		case "kinds":
			return cmdKinds(cwd)
		case "knowledge":
			return cmdKnowledge(cwd)
		}
		return cmdInstructions(cwd)
	case "config":
		if len(p.pos) > 0 {
			return use("unrecognized arguments: " + strings.Join(p.pos, " "))
		}
		return cmdConfig(cwd, p.bools["--defaults"])
	case "stats":
		if len(p.pos) > 0 {
			return use("unrecognized arguments: " + strings.Join(p.pos, " "))
		}
		return cmdStats(cwd, p.bools["--all"])
	case "project":
		action := "show"
		if len(p.pos) > 1 {
			return use("unrecognized arguments: " + strings.Join(p.pos[1:], " "))
		}
		if len(p.pos) == 1 {
			action = p.pos[0]
			if action != "show" && action != "path" && action != "list" {
				return use(fmt.Sprintf("argument action: invalid choice: '%s' (choose from 'show', 'path', 'list')", action))
			}
		}
		return cmdProject(cwd, action)
	case "remember":
		if len(p.pos) == 0 {
			return use("the following arguments are required: text")
		}
		return cmdRemember(cwd, p.pos)
	case "run":
		if len(p.pos) == 0 {
			return use("the following arguments are required: kind")
		}
		if len(p.pos) > 2 {
			return use("unrecognized arguments: " + strings.Join(p.pos[2:], " "))
		}
		a := runArgs{kind: p.pos[0], backend: p.values["--backend"], model: p.values["--model"],
			dryRun: p.bools["--dry-run"], noKnow: p.bools["--no-knowledge"], noGraph: p.bools["--no-graph"]}
		if len(p.pos) == 2 {
			a.brief, a.briefGiven = p.pos[1], true
		}
		if t := p.values["--ttl"]; t != nil {
			n, ok := parseInt(*t)
			if !ok {
				return use(fmt.Sprintf("argument --ttl: invalid int value: '%s'", *t))
			}
			a.ttl = n
		}
		return cmdRun(cwd, a)
	}
	return 0, nil
}

func usageFail(cmd, msg string) int {
	if cmd == "" {
		fmt.Fprintln(Stderr, mainUsage)
		fmt.Fprintf(Stderr, "openroute: error: %s\n", msg)
	} else {
		fmt.Fprintf(Stderr, "usage: openroute %s\n", commands[cmd].usage)
		fmt.Fprintf(Stderr, "openroute %s: error: %s\n", cmd, msg)
	}
	return runner.ExitUsage
}

// Main runs openroute with args (without the program name) and returns the exit code.
func Main(args []string) int {
	cwd, _ := os.Getwd()
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "-h" || a == "--help" {
			fmt.Fprint(Stdout, mainHelp())
			return 0
		}
		if a == "--version" {
			out("openroute %s", Version)
			return 0
		}
		if a == "-C" || a == "--cwd" {
			if i+1 >= len(args) {
				return usageFail("", "argument -C/--cwd: expected one argument")
			}
			i++
			cwd = args[i]
			continue
		}
		if v, ok := strings.CutPrefix(a, "--cwd="); ok {
			cwd = v
			continue
		}
		if strings.HasPrefix(a, "-C") && len(a) > 2 {
			cwd = strings.TrimPrefix(a[2:], "=")
			continue
		}
		if strings.HasPrefix(a, "--") && len(a) > 2 {
			if full, err := matchLong(strings.SplitN(a, "=", 2)[0], []string{"--version", "--cwd", "--help"}); err == nil {
				args = append(append(append([]string{}, args[:i]...), strings.Replace(a, strings.SplitN(a, "=", 2)[0], full, 1)), args[i+1:]...)
				i--
				continue
			}
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			return usageFail("", "unrecognized arguments: "+a)
		}
		break
	}
	if i >= len(args) {
		return usageFail("", "the following arguments are required: command")
	}
	name := args[i]
	if _, ok := commands[name]; !ok {
		return usageFail("", fmt.Sprintf("argument command: invalid choice: '%s' (choose from %s)", name, quoteList(commandOrder)))
	}
	p, err := parseCommand(name, args[i+1:])
	if err != nil {
		return usageFail(name, err.Error())
	}
	if p.help {
		fmt.Fprintf(Stdout, "usage: openroute %s\n\n%s\n", commands[name].usage, commands[name].help)
		return 0
	}
	code, err := dispatch(cwd, name, p)
	if err != nil {
		var ue *usageError
		var ce *config.Error
		switch {
		case errors.As(err, &ue):
			return usageFail(ue.cmd, ue.msg)
		case errors.As(err, &ce):
			errf("%s", ce.Msg)
			return runner.ExitUsage
		default:
			errf("%v", err)
			if code == 0 {
				code = 1
			}
		}
	}
	return code
}

func quoteList(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = "'" + s + "'"
	}
	return strings.Join(q, ", ")
}
