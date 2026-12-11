// Package tui is openroute's interactive terminal UI: an overview of the
// project's config, CLI accounts (add, sign in, test, remove), kinds' routes
// (reorder, add, remove, change model), running a brief, and the project's run
// history. Every config change goes through configedit, so it is validated
// before it is written.
package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"

	"openrouting/internal/accounts"
	"openrouting/internal/config"
	"openrouting/internal/configedit"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
)

// TestResult is the outcome of an account test.
type TestResult struct {
	Outcome string  `json:"outcome"`
	Status  string  `json:"status"`
	Reason  string  `json:"reason"`
	Seconds float64 `json:"seconds"`
}

func (r TestResult) String() string {
	if r.Outcome == "done" {
		return fmt.Sprintf("%s in %.1fs", r.Status, r.Seconds)
	}
	if r.Reason == "" {
		return r.Outcome
	}
	return r.Outcome + ": " + r.Reason
}

// Options configure the TUI. Only Cwd is required; the functions default to
// the real thing and are replaced in tests.
type Options struct {
	Cwd string
	// Exe is openroute's own executable, used to run account tests in a child process.
	Exe string
	// Check checks every account's sign-in.
	Check func(cfg *ojson.Object, accts []accounts.Account) map[string]accounts.Status
	// Test runs the connection test for a backend.
	Test func(name string) TestResult
	// Login is the sign-in command for an account.
	Login func(a accounts.Account, backend *ojson.Object) (*exec.Cmd, error)
	// Exec hands the terminal to cmd and reports back when it exits (tea.ExecProcess).
	Exec func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd
	// Command builds a child `openroute -C Cwd ARGS...` (the Run tab's runs and previews).
	Command func(args ...string) (*exec.Cmd, error)
}

// Run opens the TUI and returns when the user quits.
func Run(opts Options) error {
	m, err := New(opts)
	if err != nil {
		return err
	}
	_, err = tea.NewProgram(m).Run()
	return err
}

const (
	tabOverview = iota
	tabAccounts
	tabRoutes
	tabRun
	tabHistory
	tabHelp
)

var tabNames = []string{"Overview", "Accounts", "Routes", "Run", "History", "Help"}

// Model is the TUI state.
type Model struct {
	opts    Options
	project *projects.Project
	set     *configedit.Set
	cfg     *ojson.Object
	loadErr error

	tab           int
	width, height int

	accts    []accounts.Account
	status   map[string]accounts.Status
	checking bool
	acctSel  int
	testing  map[string]bool
	tests    map[string]TestResult
	clis     map[string]bool // CLI name -> installed

	kinds      []string
	kindSel    int
	stepSel    int
	focusSteps bool
	useProject bool
	draft      map[string][]*ojson.Object

	brief      briefValues
	briefForm  bool // the open form is the brief editor
	runKindSel int
	run        *runState
	runView    bool // the Run tab shows the run's output
	runSeq     int

	runs    []*ojson.Object // this project's ledger, oldest first
	notes   []string        // memory notes, oldest first
	histSel int             // index into the runs, newest first

	form     *huh.Form
	formDone func() tea.Cmd

	flash    string
	flashBad bool
	quitArm  bool
}

type statusMsg map[string]accounts.Status

type testMsg struct {
	name string
	res  TestResult
}

type loginMsg struct {
	name string
	err  error
}

// New builds the model and loads the config.
func New(opts Options) (*Model, error) {
	if opts.Check == nil {
		opts.Check = func(cfg *ojson.Object, accts []accounts.Account) map[string]accounts.Status {
			return accounts.CheckAll(context.Background(), cfg, accts)
		}
	}
	if opts.Test == nil {
		opts.Test = childTester(opts.Exe, opts.Cwd)
	}
	if opts.Login == nil {
		opts.Login = accounts.LoginCommand
	}
	if opts.Exec == nil {
		opts.Exec = func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd { return tea.ExecProcess(cmd, done) }
	}
	if opts.Command == nil {
		opts.Command = childCommand(opts.Exe, opts.Cwd)
	}
	m := &Model{opts: opts, status: map[string]accounts.Status{}, testing: map[string]bool{},
		tests: map[string]TestResult{}, draft: map[string][]*ojson.Object{}, width: 100, height: 30}
	m.reload()
	if m.project == nil {
		return nil, m.loadErr
	}
	return m, nil
}

// childTester runs `openroute account test NAME --json` so the CLI's own
// output cannot draw over the TUI.
func childTester(exe, cwd string) func(string) TestResult {
	return func(name string) TestResult {
		if exe == "" {
			return TestResult{Outcome: "error", Reason: "openroute's executable is unknown"}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "-C", cwd, "account", "test", name, "--json")
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		_ = cmd.Run()
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		var r TestResult
		if json.Unmarshal([]byte(lines[len(lines)-1]), &r) != nil || r.Outcome == "" {
			msg := strings.TrimSpace(errb.String())
			if i := strings.LastIndex(msg, "\n"); i >= 0 {
				msg = msg[i+1:]
			}
			return TestResult{Outcome: "error", Reason: msg}
		}
		return r
	}
}

// reload rereads the config files; the routes draft is kept.
func (m *Model) reload() {
	m.loadErr = nil
	p, err := projects.Resolve(m.opts.Cwd, false)
	if err != nil {
		m.loadErr = err
		return
	}
	m.project = p
	m.reloadHistory()
	s, err := configedit.Open(p.ConfigPath())
	if err != nil {
		m.loadErr = err
		return
	}
	m.set = s
	cfg, err := s.Effective()
	if err != nil {
		m.loadErr = err
		m.cfg, m.accts, m.kinds = nil, nil, nil
		return
	}
	m.cfg = cfg
	m.accts = accounts.List(cfg)
	m.kinds = cfg.Obj("kinds").Keys()
	m.acctSel = clamp(m.acctSel, len(m.accts))
	m.kindSel = clamp(m.kindSel, len(m.kinds))
	m.runKindSel = clamp(m.runKindSel, len(m.kinds))
	m.clis = map[string]bool{}
	for _, c := range accounts.CLIs {
		_, err := exec.LookPath(c.Exe)
		m.clis[c.Name] = err == nil
	}
}

func clamp(i, n int) int {
	if i >= n {
		i = n - 1
	}
	if i < 0 {
		i = 0
	}
	return i
}

func (m *Model) say(bad bool, format string, a ...any) {
	m.flash, m.flashBad = fmt.Sprintf(format, a...), bad
}

func (m *Model) checkStatus() tea.Cmd {
	if m.cfg == nil {
		return nil
	}
	m.checking = true
	cfg, accts, check := m.cfg, m.accts, m.opts.Check
	return func() tea.Msg { return statusMsg(check(cfg, accts)) }
}

// Init starts the first sign-in check.
func (m *Model) Init() tea.Cmd { return m.checkStatus() }

// ------------------------------------------------------------------ update

// Update handles a message.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.sizeRunView()
	case runPollMsg:
		return m, m.onRunPoll(msg)
	case statusMsg:
		m.checking = false
		m.status = msg
		return m, nil
	case testMsg:
		delete(m.testing, msg.name)
		m.tests[msg.name] = msg.res
		m.say(msg.res.Outcome != "done", "%s: %s", msg.name, msg.res)
		return m, nil
	case loginMsg:
		if msg.err != nil {
			m.say(true, "%s: sign-in ended with %v", msg.name, msg.err)
		} else {
			m.say(false, "%s: sign-in finished; checking status", msg.name)
		}
		return m, m.checkStatus()
	}

	if m.form != nil {
		if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "esc" {
			m.closeForm()
			return m, nil
		}
		f, cmd := m.form.Update(msg)
		m.form = f.(*huh.Form)
		switch m.form.State {
		case huh.StateCompleted:
			done := m.formDone
			m.form, m.formDone, m.briefForm = nil, nil, false
			return m, done()
		case huh.StateAborted:
			m.closeForm()
			return m, nil
		}
		return m, cmd
	}

	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	key := k.String()
	if key != "q" {
		m.quitArm = false
	}
	switch key {
	case "ctrl+c":
		m.run.stop(3 * time.Second)
		return m, tea.Quit
	case "q":
		if !m.quitArm {
			switch {
			case m.run.running():
				m.quitArm = true
				m.say(true, "a run is in progress: press q again to stop it and quit")
				return m, nil
			case len(m.draft) > 0:
				m.quitArm = true
				m.say(true, "unsaved route changes: press q again to quit without them, or w to save")
				return m, nil
			}
		}
		m.run.stop(3 * time.Second)
		return m, tea.Quit
	case "tab":
		m.tab = (m.tab + 1) % len(tabNames)
		return m, nil
	case "shift+tab":
		m.tab = (m.tab + len(tabNames) - 1) % len(tabNames)
		return m, nil
	case "1", "2", "3", "4", "5", "6":
		m.tab = int(key[0] - '1')
		return m, nil
	case "r":
		m.reload()
		m.say(false, "reloaded")
		return m, m.checkStatus()
	}
	switch m.tab {
	case tabAccounts:
		return m, m.accountKey(key)
	case tabRoutes:
		return m, m.routeKey(key)
	case tabRun:
		return m, m.runTabKey(key)
	case tabHistory:
		return m, m.historyKey(key)
	}
	return m, nil
}

// ------------------------------------------------------------------ accounts

func (m *Model) selected() (accounts.Account, bool) {
	if m.acctSel < len(m.accts) {
		return m.accts[m.acctSel], true
	}
	return accounts.Account{}, false
}

func (m *Model) accountKey(key string) tea.Cmd {
	switch key {
	case "up", "k":
		m.acctSel = clamp(m.acctSel-1, len(m.accts))
	case "down", "j":
		m.acctSel = clamp(m.acctSel+1, len(m.accts))
	case "s":
		m.say(false, "checking sign-in status")
		return m.checkStatus()
	case "a":
		return m.addForm()
	case "l":
		a, ok := m.selected()
		if !ok {
			return nil
		}
		cmd, err := m.opts.Login(a, m.cfg.Obj("backends").Obj(a.Name))
		if err != nil {
			m.say(true, "%v", err)
			return nil
		}
		name := a.Name
		return m.opts.Exec(cmd, func(err error) tea.Msg { return loginMsg{name, err} })
	case "t":
		a, ok := m.selected()
		if !ok || m.testing[a.Name] {
			return nil
		}
		m.testing[a.Name] = true
		m.say(false, "testing %s (a tiny read-only brief)", a.Name)
		name, test := a.Name, m.opts.Test
		return func() tea.Msg { return testMsg{name, test(name)} }
	case "d", "x":
		a, ok := m.selected()
		if !ok {
			return nil
		}
		src := m.set.BackendSource(a.Name)
		if src == "built-in" {
			m.say(true, "%s is built in and cannot be removed", a.Name)
			return nil
		}
		var yes bool
		m.openForm(huh.NewForm(huh.NewGroup(huh.NewConfirm().
			Title(fmt.Sprintf("Remove backend %s from the %s config?", a.Name, src)).
			Description("Its route steps go too. Its login folder is left as it is.").
			Affirmative("Remove").Negative("Keep").Value(&yes))), func() tea.Cmd {
			if yes {
				m.removeAccount(a, src)
			}
			return nil
		})
	}
	return nil
}

func (m *Model) openForm(f *huh.Form, done func() tea.Cmd) tea.Cmd {
	return m.openFormWidth(f, 76, done)
}

func (m *Model) openFormWidth(f *huh.Form, maxWidth int, done func() tea.Cmd) tea.Cmd {
	w := m.width - 4
	if w > maxWidth {
		w = maxWidth
	}
	m.form = f.WithShowHelp(true).WithWidth(w)
	m.formDone = done
	m.flash = ""
	return m.form.Init()
}

// closeForm drops the open form; the brief editor keeps what was typed.
func (m *Model) closeForm() {
	m.form, m.formDone = nil, nil
	if m.briefForm {
		m.briefForm = false
		m.say(false, "brief kept as typed")
		return
	}
	m.say(false, "cancelled")
}

type addValues struct {
	cli, name, dir, model, layer string
	kinds                        []string
}

func (m *Model) addForm() tea.Cmd {
	if m.cfg == nil {
		return nil
	}
	v := &addValues{cli: "claude", layer: "global"}
	projectOption := "project config: only this project"
	if m.project != nil {
		projectOption = fmt.Sprintf("project config: only %s (%s)", m.project.Name, tildePath(m.project.Root))
	}
	backends := m.cfg.Obj("backends")
	f := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title("CLI").Options(huh.NewOptions(accounts.MultiCLIs()...)...).Value(&v.cli),
		huh.NewInput().Title("Account name").Description("a new backend name, e.g. claude-2").Value(&v.name).
			Validate(func(s string) error {
				switch {
				case !configedit.ValidName(s):
					return fmt.Errorf("use letters, digits, '.', '_' and '-'")
				case backends.Has(s):
					return fmt.Errorf("backend %s already exists", s)
				}
				return nil
			}),
		huh.NewInput().Title("Login folder").Description("empty: ~/.NAME").Value(&v.dir),
		huh.NewMultiSelect[string]().Title("Add it to these routes (as the last step)").
			Options(huh.NewOptions(m.kinds...)...).Value(&v.kinds),
		huh.NewInput().Title("Model for those steps").Description("empty: the CLI's default").Value(&v.model),
		huh.NewSelect[string]().Title("Where should it be saved?").Options(
			huh.NewOption("global config: every project", "global"),
			huh.NewOption(projectOption, "project")).Value(&v.layer),
	).Title("Add an account"))
	return m.openForm(f, func() tea.Cmd { return m.addAccount(v) })
}

func (m *Model) addAccount(v *addValues) tea.Cmd {
	project := v.layer == "project"
	if project {
		if _, err := projects.Resolve(m.opts.Cwd, true); err != nil {
			m.say(true, "%v", err)
			return nil
		}
	}
	l, err := m.set.Layer(project)
	if err == nil {
		var a accounts.Account
		a, err = accounts.Add(m.set, l, accounts.AddSpec{CLI: v.cli, Name: v.name, Dir: v.dir, Kinds: v.kinds, Model: v.model})
		if err == nil {
			_, err = m.set.Save(l)
		}
		if err == nil {
			err = accounts.Prepare(a)
		}
	}
	m.reload()
	if err != nil {
		m.say(true, "%v", err)
		return nil
	}
	for i, a := range m.accts {
		if a.Name == v.name {
			m.acctSel = i
		}
	}
	m.say(false, "added %s; press l to sign in", v.name)
	return m.checkStatus()
}

func (m *Model) removeAccount(a accounts.Account, src string) {
	l, err := m.set.Layer(src == "project")
	if err == nil {
		_, err = l.RemoveBackend(a.Name)
		if err == nil {
			_, err = m.set.Save(l)
		}
	}
	m.reload()
	if err != nil {
		m.say(true, "%v", err)
		return
	}
	delete(m.tests, a.Name)
	m.say(false, "removed %s", a.Name)
}

// ------------------------------------------------------------------ routes

func (m *Model) layer() *configedit.Layer {
	l, err := m.set.Layer(m.useProject)
	if err != nil {
		return m.set.Global
	}
	return l
}

func (m *Model) kind() string {
	if m.kindSel < len(m.kinds) {
		return m.kinds[m.kindSel]
	}
	return ""
}

// steps is the route being edited for the selected kind: the draft, else the layer's.
func (m *Model) steps() []*ojson.Object {
	k := m.kind()
	if d, ok := m.draft[k]; ok {
		return d
	}
	if m.set == nil || k == "" {
		return nil
	}
	s, _ := m.set.Route(m.layer(), k)
	return s
}

func (m *Model) setSteps(steps []*ojson.Object) {
	m.draft[m.kind()] = steps
	m.stepSel = clamp(m.stepSel, len(steps))
}

func (m *Model) routeKey(key string) tea.Cmd {
	if m.cfg == nil {
		return nil
	}
	steps := m.steps()
	switch key {
	case "w", "ctrl+s":
		m.saveRoutes()
		return nil
	case "u":
		m.draft = map[string][]*ojson.Object{}
		m.say(false, "changes discarded")
		return nil
	case "p":
		if len(m.draft) > 0 {
			m.say(true, "save (w) or discard (u) the changes before switching config")
			return nil
		}
		m.useProject = !m.useProject
		m.stepSel = 0
		return nil
	case "right", "l", "enter":
		m.focusSteps = true
		return nil
	case "left", "h", "esc":
		m.focusSteps = false
		return nil
	}
	if !m.focusSteps {
		switch key {
		case "up", "k":
			m.kindSel = clamp(m.kindSel-1, len(m.kinds))
			m.stepSel = 0
		case "down", "j":
			m.kindSel = clamp(m.kindSel+1, len(m.kinds))
			m.stepSel = 0
		case "a":
			return m.addStepForm()
		}
		return nil
	}
	switch key {
	case "up", "k":
		m.stepSel = clamp(m.stepSel-1, len(steps))
	case "down", "j":
		m.stepSel = clamp(m.stepSel+1, len(steps))
	case "K", "shift+up":
		if m.stepSel > 0 {
			m.setSteps(configedit.Move(steps, m.stepSel, m.stepSel-1))
			m.stepSel--
		}
	case "J", "shift+down":
		if m.stepSel < len(steps)-1 {
			m.setSteps(configedit.Move(steps, m.stepSel, m.stepSel+1))
			m.stepSel++
		}
	case "d", "x":
		if len(steps) <= 1 {
			m.say(true, "a route needs at least one step")
			return nil
		}
		out := append(append([]*ojson.Object(nil), steps[:m.stepSel]...), steps[m.stepSel+1:]...)
		m.setSteps(out)
	case "a":
		return m.addStepForm()
	case "m":
		if m.stepSel >= len(steps) {
			return nil
		}
		model := ojson.Str(steps[m.stepSel].Val("model"))
		if steps[m.stepSel].Val("model") == nil {
			model = ""
		}
		idx := m.stepSel
		return m.openForm(huh.NewForm(huh.NewGroup(huh.NewInput().
			Title("Model for "+ojson.Str(steps[idx].Val("backend"))).
			Description("empty: the CLI's default").Value(&model))), func() tea.Cmd {
			cur := m.steps()
			out := make([]*ojson.Object, len(cur))
			copy(out, cur)
			st := ojson.Clone(cur[idx]).(*ojson.Object)
			if strings.TrimSpace(model) == "" {
				st.Delete("model")
			} else {
				st.Set("model", strings.TrimSpace(model))
			}
			out[idx] = st
			m.setSteps(out)
			return nil
		})
	}
	return nil
}

func (m *Model) addStepForm() tea.Cmd {
	backend, model := "", ""
	names := m.cfg.Obj("backends").Keys()
	f := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title("Backend to add to "+m.kind()).Options(huh.NewOptions(names...)...).Value(&backend),
		huh.NewInput().Title("Model").Description("empty: the CLI's default").Value(&model),
	))
	return m.openForm(f, func() tea.Cmd {
		st := ojson.NewObject()
		st.Set("backend", backend)
		if strings.TrimSpace(model) != "" {
			st.Set("model", strings.TrimSpace(model))
		}
		m.setSteps(append(append([]*ojson.Object(nil), m.steps()...), st))
		m.stepSel = len(m.steps()) - 1
		m.focusSteps = true
		return nil
	})
}

func (m *Model) saveRoutes() {
	if len(m.draft) == 0 {
		m.say(false, "nothing to save")
		return
	}
	l := m.layer()
	if m.useProject {
		if _, err := projects.Resolve(m.opts.Cwd, true); err != nil {
			m.say(true, "%v", err)
			return
		}
	}
	var err error
	for k, steps := range m.draft {
		if err = m.set.SetRoute(l, k, steps); err != nil {
			break
		}
	}
	if err == nil {
		_, err = m.set.Save(l)
	}
	m.reload() // drops half-applied edits when the save failed
	if err != nil {
		m.say(true, "%v", err)
		return
	}
	m.draft = map[string][]*ojson.Object{}
	m.say(false, "saved %s", tildePath(l.Path))
}

func tildePath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

// ------------------------------------------------------------------ view

var (
	cTitle  = lipgloss.Color("12")
	cGood   = lipgloss.Color("10")
	cWarn   = lipgloss.Color("11")
	cBad    = lipgloss.Color("9")
	cDim    = lipgloss.Color("8")
	sBold   = lipgloss.NewStyle().Bold(true)
	sTitle  = lipgloss.NewStyle().Bold(true).Foreground(cTitle)
	sDim    = lipgloss.NewStyle().Foreground(cDim)
	sGood   = lipgloss.NewStyle().Foreground(cGood)
	sWarn   = lipgloss.NewStyle().Foreground(cWarn)
	sBad    = lipgloss.NewStyle().Foreground(cBad)
	sActive = lipgloss.NewStyle().Bold(true).Reverse(true).Padding(0, 1)
	sTab    = lipgloss.NewStyle().Padding(0, 1)
)

// View renders the screen.
func (m *Model) View() tea.View {
	var b strings.Builder
	name := ""
	if m.project != nil {
		name = m.project.Name
	}
	b.WriteString(sTitle.Render("openroute") + sDim.Render(" · "+name) + "   ")
	for i, t := range tabNames {
		label := fmt.Sprintf("%d %s", i+1, t)
		if i == m.tab {
			b.WriteString(sActive.Render(label))
		} else {
			b.WriteString(sTab.Render(label))
		}
	}
	b.WriteString("\n\n")
	switch {
	case m.form != nil:
		b.WriteString(m.form.View())
		if m.briefForm {
			b.WriteString("\n" + m.briefSize() + "\n" + sDim.Render("esc closes the editor and keeps what you typed"))
		} else {
			b.WriteString("\n" + sDim.Render("esc cancel"))
		}
	case m.loadErr != nil && m.tab != tabHelp:
		b.WriteString(sBad.Render("The config does not load: "+m.loadErr.Error()) + "\n\n")
		b.WriteString("Fix the file and press r to reload, or see `openroute doctor`.\n")
	default:
		switch m.tab {
		case tabOverview:
			b.WriteString(m.viewOverview())
		case tabAccounts:
			b.WriteString(m.viewAccounts())
		case tabRoutes:
			b.WriteString(m.viewRoutes())
		case tabRun:
			b.WriteString(m.viewRun())
		case tabHistory:
			b.WriteString(m.viewHistory())
		case tabHelp:
			b.WriteString(helpText)
		}
	}
	b.WriteString("\n")
	if m.flash != "" {
		st := sGood
		if m.flashBad {
			st = sWarn
		}
		b.WriteString(st.Render(m.flash) + "\n")
	}
	if m.form == nil {
		b.WriteString(sDim.Render(m.hints()))
	}
	v := tea.NewView(lipgloss.NewStyle().MaxWidth(m.width).Render(b.String()))
	v.AltScreen = true
	return v
}

func (m *Model) hints() string {
	common := "tab/1-6 switch · r reload · q quit"
	switch m.tab {
	case tabRun:
		switch {
		case m.runView && m.run.running():
			return "c cancel · ↑↓ pgup/pgdn scroll · esc back · " + common
		case m.runView && m.run != nil:
			return "↑↓ pgup/pgdn scroll · esc back · " + common
		}
		return "e brief · ↑↓ kind · enter run · p preview · o output · x clear · " + common
	case tabHistory:
		return "↑↓ select · n add a memory note · " + common
	case tabAccounts:
		return "↑↓ select · a add · l sign in · t test · d remove · s status · " + common
	case tabRoutes:
		if m.focusSteps {
			return "↑↓ step · J/K move down/up · a add · m model · d remove · ← kinds · p global/project · w save · u undo · " + common
		}
		return "↑↓ kind · → steps · a add step · p global/project · w save · u undo · " + common
	}
	return common
}

// table renders rows with columns padded to the widest cell; sel is the selected row or -1.
func table(header []string, rows [][]string, sel int, color func(r, c int, s string) string) string {
	w := make([]int, len(header))
	for c, h := range header {
		w[c] = lipgloss.Width(h)
	}
	for _, r := range rows {
		for c, cell := range r {
			if x := lipgloss.Width(cell); x > w[c] {
				w[c] = x
			}
		}
	}
	line := func(cells []string, r int) string {
		var parts []string
		for c, cell := range cells {
			pad := cell + strings.Repeat(" ", w[c]-lipgloss.Width(cell))
			if color != nil && r >= 0 {
				pad = color(r, c, pad)
			}
			parts = append(parts, pad)
		}
		return strings.TrimRight(strings.Join(parts, "  "), " ")
	}
	var b strings.Builder
	b.WriteString("  " + sBold.Render(line(header, -1)) + "\n")
	for i, r := range rows {
		marker := "  "
		if i == sel {
			marker = sTitle.Render("› ")
		}
		b.WriteString(marker + line(r, i) + "\n")
	}
	return b.String()
}

func statusStyle(s accounts.Status, text string) string {
	switch {
	case s.SignedIn:
		return sGood.Render(text)
	case s.State == "not signed in":
		return sWarn.Render(text)
	case s.State == "error" || s.State == "not installed":
		return sBad.Render(text)
	}
	return sDim.Render(text)
}

func (m *Model) statusText(name string) (accounts.Status, string) {
	st, ok := m.status[name]
	switch {
	case !ok && m.checking:
		return st, "checking…"
	case !ok:
		return st, "-"
	}
	return st, st.String()
}

func (m *Model) viewOverview() string {
	var b strings.Builder
	p := m.project
	b.WriteString(sBold.Render("Project") + "  " + p.Name + sDim.Render("  ("+p.ID+")") + "\n")
	b.WriteString("         " + tildePath(p.Root) + "\n\n")
	b.WriteString(sBold.Render("Config files") + "\n")
	for _, l := range []*configedit.Layer{m.set.Global, m.set.Project} {
		if l == nil {
			continue
		}
		state := sDim.Render("not created yet")
		if _, err := os.Stat(l.Path); err == nil {
			state = sGood.Render("in use")
		}
		b.WriteString(fmt.Sprintf("  %-8s %s  %s\n", l.Name, tildePath(l.Path), state))
	}
	b.WriteString("\n" + sBold.Render("Routes") + "\n")
	var rows [][]string
	for _, k := range m.kinds {
		kind := m.cfg.Obj("kinds").Obj(k)
		rows = append(rows, []string{k, kind.Str("mode"), m.set.RouteSource(k), routeLine(configedit.Steps(kind.Val("route")))})
	}
	b.WriteString(table([]string{"KIND", "MODE", "FROM", "ROUTE"}, rows, -1, nil))
	b.WriteString("\n" + sBold.Render("CLIs") + "  ")
	var parts []string
	for _, c := range accounts.CLIs {
		if m.clis[c.Name] {
			parts = append(parts, sGood.Render(c.Name))
		} else {
			parts = append(parts, sDim.Render(c.Name+" (not installed)"))
		}
	}
	b.WriteString(strings.Join(parts, "  ") + "\n")
	signed, total := 0, 0
	for _, a := range m.accts {
		if a.CLI == nil {
			continue
		}
		total++
		if m.status[a.Name].SignedIn {
			signed++
		}
	}
	note := fmt.Sprintf("%d of %d CLI backends signed in", signed, total)
	if m.checking {
		note = "checking sign-in status…"
	}
	b.WriteString(sBold.Render("Accounts") + "  " + note + sDim.Render("  (tab 2 to manage)") + "\n")
	return b.String()
}

func routeLine(steps []*ojson.Object) string {
	parts := make([]string, len(steps))
	for i, s := range steps {
		parts[i] = configedit.StepString(s)
	}
	return strings.Join(parts, " → ")
}

func (m *Model) viewAccounts() string {
	if len(m.accts) == 0 {
		return "No backends.\n"
	}
	var rows [][]string
	var sts []accounts.Status
	for _, a := range m.accts {
		cli := "-"
		if a.CLI != nil {
			cli = a.CLI.Name
		}
		st, text := m.statusText(a.Name)
		sts = append(sts, st)
		test := ""
		if m.testing[a.Name] {
			test = "testing…"
		} else if r, ok := m.tests[a.Name]; ok {
			test = r.String()
		}
		kinds := strings.Join(a.Kinds, ",")
		rows = append(rows, []string{a.Name, cli, a.Location(), m.set.BackendSource(a.Name), text, kinds, test})
	}
	color := func(r, c int, s string) string {
		switch c {
		case 4:
			return statusStyle(sts[r], s)
		case 6:
			if res, ok := m.tests[m.accts[r].Name]; ok && !m.testing[m.accts[r].Name] {
				if res.Outcome == "done" {
					return sGood.Render(s)
				}
				return sBad.Render(s)
			}
		}
		return s
	}
	out := table([]string{"NAME", "CLI", "LOGIN", "IN", "STATUS", "KINDS", "TEST"}, rows, m.acctSel, color)
	if a, ok := m.selected(); ok && a.Description != "" {
		out += "\n" + sDim.Render(a.Name+": "+a.Description) + "\n"
	}
	return out
}

func (m *Model) viewRoutes() string {
	var b strings.Builder
	l := m.layer()
	which := "global config"
	if m.useProject {
		which = "this project's config"
	}
	b.WriteString(sBold.Render("Editing the "+which) + sDim.Render("  "+tildePath(l.Path)+"  (p to switch)") + "\n\n")

	var left strings.Builder
	for i, k := range m.kinds {
		label := fmt.Sprintf("%-10s %-5s %s", k, m.cfg.Obj("kinds").Obj(k).Str("mode"), m.set.RouteSource(k))
		if _, ok := m.draft[k]; ok {
			label += " *"
		}
		switch {
		case i == m.kindSel && !m.focusSteps:
			left.WriteString(sTitle.Render("› "+label) + "\n")
		case i == m.kindSel:
			left.WriteString(sBold.Render("  "+label) + "\n")
		default:
			left.WriteString("  " + label + "\n")
		}
	}

	var right strings.Builder
	k := m.kind()
	right.WriteString(sBold.Render("Route for "+k) + "\n")
	for i, s := range m.steps() {
		line := fmt.Sprintf("%d. %s", i+1, configedit.StepString(s))
		if ojson.Truthy(s.Val("agent")) {
			line += sDim.Render("  agent " + ojson.Str(s.Val("agent")))
		}
		if m.focusSteps && i == m.stepSel {
			right.WriteString(sTitle.Render("› "+line) + "\n")
		} else {
			right.WriteString("  " + line + "\n")
		}
	}
	if !l.SetsRoute(k) {
		if _, ok := m.draft[k]; !ok {
			right.WriteString(sDim.Render("  (inherited; editing it makes this config set its own)") + "\n")
		}
	}
	if !m.useProject && m.set.RouteSource(k) == "project" {
		right.WriteString(sWarn.Render("  This project sets its own route for "+k+",\n  so global changes do not apply here.") + "\n")
	}
	b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, left.String(), "    ", right.String()))
	if len(m.draft) > 0 {
		var ks []string
		for _, kk := range m.kinds {
			if _, ok := m.draft[kk]; ok {
				ks = append(ks, kk)
			}
		}
		b.WriteString("\n" + sWarn.Render("Unsaved: "+strings.Join(ks, ", ")+" (w to save, u to discard)") + "\n")
	}
	return b.String()
}

const helpText = `Keys
  tab, shift+tab, 1-6   switch tabs          r   reload the config files
  q                     quit                 ctrl+c  quit at once (stops a run)

Accounts
  a  add an account: a backend that runs claude or codex with its own login
     folder (CLAUDE_CONFIG_DIR / CODEX_HOME), so one machine can use several
     subscriptions
  l  sign in (the CLI's own login runs in this terminal, then you come back)
  t  test: send a tiny read-only brief and show the result
  d  remove the backend and its route steps (the login folder is kept)
  s  check sign-in status again

Routes
  Each kind tries its route's backends in order until one is available.
  ↑↓ choose a kind, → to edit its steps: J/K move, a add, m model, d remove.
  p switches between the global config and this project's config; a project
  route replaces the global one for that kind. w saves (checked first),
  u discards. To drop a project's own route: openroute route reset KIND --project

Run
  e  write the brief: Task, Context (optional), Done when, Budget, Evidence
     required; the size is checked against the limits as you type
  ↑↓ choose the kind; its route and each backend's sign-in status show beside it
  p  preview the prompt (openroute run KIND --dry-run; nothing is sent)
  enter  run it (write-mode kinds ask first); the output shows as it arrives,
     including fallbacks and the final STATUS. c cancels, esc goes back,
     o shows the last output again. Runs are logged like any other run.

History
  This project's runs, newest first, with the same totals as openroute stats.
  n adds a memory note (openroute remember); the newest go with every brief.

Same from the command line
  openroute account list | add | login | test | remove
  openroute route show | set | add | remove | move | reset
  openroute run KIND · openroute stats · openroute remember NOTE
`

// Errorf is a usage error from the TUI command.
func Errorf(format string, a ...any) error { return &config.Error{Msg: fmt.Sprintf(format, a...)} }
