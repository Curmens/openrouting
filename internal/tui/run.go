package tui

// The Run tab: write a brief, pick a kind, preview the prompt, and run it.
// Runs go through `openroute run KIND` in a child process, so they behave
// exactly like scripted runs (same checks, fallbacks, exit codes and ledger
// line); the TUI shows the child's output as it arrives.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"

	"openrouting/internal/brief"
	"openrouting/internal/configedit"
	"openrouting/internal/ojson"
	"openrouting/internal/runner"
)

// briefValues are the brief's fields as typed in the Run tab.
type briefValues struct{ task, context, done, budget, evidence string }

var briefFields = []string{"Task", "Context", "Done when", "Budget", "Evidence required"}

func (b *briefValues) values() []string {
	return []string{b.task, b.context, b.done, b.budget, b.evidence}
}

// text is the brief as sent: one "Field: value" block per filled-in field.
func (b *briefValues) text() string {
	var s strings.Builder
	for i, v := range b.values() {
		if v = strings.TrimSpace(v); v != "" {
			s.WriteString(briefFields[i] + ": " + v + "\n")
		}
	}
	return s.String()
}

func (b *briefValues) empty() bool { return b.text() == "" }

// runLine is one line of the child's output.
type runLine struct {
	text   string
	stderr bool
}

// runState is one child run (or prompt preview). The reader goroutines add
// lines under mu; the TUI takes them on each poll.
type runState struct {
	id      int
	kind    string
	route   string
	preview bool
	cmd     *exec.Cmd
	start   time.Time
	done    chan struct{} // closed when the child has exited

	mu       sync.Mutex
	pending  []runLine
	exited   bool
	exitCode int
	exitErr  error

	// TUI side.
	lines     []runLine
	rendered  []string
	finished  bool
	elapsed   time.Duration
	code      int
	err       error
	cancelled bool
	vp        viewport.Model
}

type runPollMsg struct{ id int }

func pollRun(id int) tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return runPollMsg{id} })
}

func (rs *runState) add(l runLine) {
	rs.mu.Lock()
	rs.pending = append(rs.pending, l)
	rs.mu.Unlock()
}

// take returns the lines that arrived since the last call and whether the child has exited.
func (rs *runState) take() ([]runLine, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	lines := rs.pending
	rs.pending = nil
	return lines, rs.exited
}

func (rs *runState) running() bool { return rs != nil && !rs.finished }

// interrupt asks the child to stop: it stops its backend and exits 130.
func (rs *runState) interrupt() {
	if !rs.running() || rs.cmd.Process == nil {
		return
	}
	rs.cancelled = true
	if runtime.GOOS == "windows" {
		_ = rs.cmd.Process.Kill()
		return
	}
	_ = rs.cmd.Process.Signal(os.Interrupt)
}

// stop interrupts the child and waits up to d for it, then kills it.
func (rs *runState) stop(d time.Duration) {
	if !rs.running() {
		return
	}
	rs.interrupt()
	select {
	case <-rs.done:
	case <-time.After(d):
		_ = rs.cmd.Process.Kill()
	}
}

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]`)

// cleanLine drops terminal escapes and control characters from a line.
func cleanLine(s string) string {
	s = strings.TrimRight(s, "\r\n")
	s = ansiRE.ReplaceAllString(s, "")
	if i := strings.LastIndex(s, "\r"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func readLines(r io.Reader, stderr bool, rs *runState, wg *sync.WaitGroup) {
	defer wg.Done()
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		s, err := br.ReadString('\n')
		if s != "" {
			rs.add(runLine{cleanLine(s), stderr})
		}
		if err != nil {
			return
		}
	}
}

// childCommand runs openroute itself with -C cwd.
func childCommand(exe, cwd string) func(args ...string) (*exec.Cmd, error) {
	return func(args ...string) (*exec.Cmd, error) {
		if exe == "" {
			return nil, errors.New("openroute's executable is unknown")
		}
		return exec.Command(exe, append([]string{"-C", cwd}, args...)...), nil
	}
}

func (m *Model) runKind() string {
	if m.runKindSel < len(m.kinds) {
		return m.kinds[m.runKindSel]
	}
	return ""
}

func (m *Model) limit(name string) int64 {
	f, _ := ojson.Float(m.cfg.Obj("limits").Val(name))
	return int64(f)
}

// briefProblem is why the brief cannot run yet, or "".
func (m *Model) briefProblem() string {
	if m.brief.empty() {
		return "the brief is empty: press e to write one"
	}
	_, err := brief.Check(m.brief.text(), m.limit("max_brief_bytes"), m.limit("warn_brief_bytes"))
	if err != nil {
		msg := err.Error()
		if i := strings.Index(msg, "\n"); i >= 0 {
			msg = msg[:i]
		}
		return msg
	}
	return ""
}

func (m *Model) briefSize() string {
	n := int64(len(m.brief.text()))
	max, warn := m.limit("max_brief_bytes"), m.limit("warn_brief_bytes")
	s := fmt.Sprintf("%d bytes · aim for under %d · limit %d", n, warn, max)
	switch {
	case n > max:
		return sBad.Render(s)
	case n > warn:
		return sWarn.Render(s)
	}
	return sDim.Render(s)
}

func (m *Model) runTabKey(key string) tea.Cmd {
	if m.cfg == nil {
		return nil
	}
	if m.runView && m.run != nil {
		switch key {
		case "esc", "o":
			m.runView = false
		case "c":
			if m.run.running() {
				m.run.interrupt()
				m.say(false, "stopping the run")
			}
		default:
			var cmd tea.Cmd
			m.run.vp, cmd = m.run.vp.Update(keyMsgOf(key))
			return cmd
		}
		return nil
	}
	switch key {
	case "up", "k":
		m.runKindSel = clamp(m.runKindSel-1, len(m.kinds))
	case "down", "j":
		m.runKindSel = clamp(m.runKindSel+1, len(m.kinds))
	case "e":
		return m.editBrief()
	case "x":
		if m.brief.empty() {
			return nil
		}
		var yes bool
		return m.openForm(huh.NewForm(huh.NewGroup(huh.NewConfirm().Title("Clear the brief?").
			Affirmative("Clear").Negative("Keep").Value(&yes))), func() tea.Cmd {
			if yes {
				m.brief = briefValues{}
				m.say(false, "brief cleared")
			}
			return nil
		})
	case "o":
		if m.run != nil {
			m.runView = true
		}
	case "p":
		return m.startRun(true)
	case "enter":
		if m.run.running() {
			m.say(true, "a run is in progress: o shows it, c there cancels it")
			return nil
		}
		if p := m.briefProblem(); p != "" {
			m.say(true, "%s", p)
			return nil
		}
		kind := m.runKind()
		if m.cfg.Obj("kinds").Obj(kind).Str("mode") == "write" {
			var yes bool
			return m.openForm(huh.NewForm(huh.NewGroup(huh.NewConfirm().
				Title(fmt.Sprintf("Run %s in write mode?", kind)).
				Description("The agent can edit files and run commands in "+tildePath(m.opts.Cwd)+".").
				Affirmative("Run").Negative("Cancel").Value(&yes))), func() tea.Cmd {
				if yes {
					return m.startRun(false)
				}
				return nil
			})
		}
		return m.startRun(false)
	}
	return nil
}

// keyMsgOf turns a key name back into a key press for the viewport.
func keyMsgOf(key string) tea.KeyPressMsg {
	switch key {
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "home":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	r := []rune(key)
	if len(r) == 1 {
		return tea.KeyPressMsg{Code: r[0], Text: key}
	}
	return tea.KeyPressMsg{}
}

func (m *Model) editBrief() tea.Cmd {
	b := &m.brief
	f := huh.NewForm(huh.NewGroup(
		huh.NewInput().Title("Task").Description("one clear goal").Value(&b.task),
		huh.NewText().Title("Context").
			Description("optional: file:line pointers, the error, short excerpts · alt+enter or ctrl+j for a new line").
			Lines(6).Value(&b.context),
		huh.NewInput().Title("Done when").Description("an exit condition you can check, e.g. go test ./... passes").Value(&b.done),
		huh.NewInput().Title("Budget").Description("e.g. at most 3 fix attempts; then report blockers").Value(&b.budget),
		huh.NewInput().Title("Evidence required").Description("e.g. test output, the final diff, file:line citations").Value(&b.evidence),
	).Title("Brief"))
	m.briefForm = true
	return m.openFormWidth(f, 100, func() tea.Cmd {
		m.briefForm = false
		if p := m.briefProblem(); p != "" {
			m.say(true, "%s", p)
		} else {
			m.say(false, "brief ready: enter runs it as %s, p previews the prompt", m.runKind())
		}
		return nil
	})
}

// startRun starts `openroute run KIND` (with --dry-run for a preview) on the brief.
func (m *Model) startRun(preview bool) tea.Cmd {
	if m.run.running() {
		m.say(true, "a run is in progress: o shows it, c there cancels it")
		return nil
	}
	if p := m.briefProblem(); p != "" {
		m.say(true, "%s", p)
		return nil
	}
	kind := m.runKind()
	args := []string{"run", kind}
	if preview {
		args = append(args, "--dry-run")
	}
	cmd, err := m.opts.Command(args...)
	if err == nil {
		cmd.Stdin = strings.NewReader(m.brief.text())
	}
	var stdout, stderr io.ReadCloser
	if err == nil {
		stdout, err = cmd.StdoutPipe()
	}
	if err == nil {
		stderr, err = cmd.StderrPipe()
	}
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		m.say(true, "could not start openroute: %v", err)
		return nil
	}
	m.runSeq++
	rs := &runState{id: m.runSeq, kind: kind, preview: preview, cmd: cmd, start: time.Now(), done: make(chan struct{}),
		route: routeLine(configedit.Steps(m.cfg.Obj("kinds").Obj(kind).Val("route"))), vp: viewport.New()}
	rs.vp.SoftWrap = true
	go func() {
		var wg sync.WaitGroup
		wg.Add(2)
		go readLines(stdout, false, rs, &wg)
		go readLines(stderr, true, rs, &wg)
		wg.Wait()
		err := cmd.Wait()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code, err = ee.ExitCode(), nil
		}
		rs.mu.Lock()
		rs.exited, rs.exitCode, rs.exitErr = true, code, err
		rs.mu.Unlock()
		close(rs.done)
	}()
	m.run, m.runView = rs, true
	m.sizeRunView()
	m.flash = ""
	return pollRun(rs.id)
}

// pollRunMsg takes new output; when the child has exited it finishes the run.
func (m *Model) onRunPoll(msg runPollMsg) tea.Cmd {
	rs := m.run
	if rs == nil || msg.id != rs.id || rs.finished {
		return nil
	}
	lines, exited := rs.take()
	if len(lines) > 0 {
		// Runs follow new output; a preview stays at the top of the prompt.
		follow := !rs.preview && (rs.vp.AtBottom() || len(rs.lines) == 0)
		for _, l := range lines {
			rs.lines = append(rs.lines, l)
			rs.rendered = append(rs.rendered, styleRunLine(l))
		}
		rs.vp.SetContentLines(rs.rendered)
		if follow {
			rs.vp.GotoBottom()
		}
	}
	rs.elapsed = time.Since(rs.start)
	if !exited {
		return pollRun(rs.id)
	}
	rs.mu.Lock()
	rs.code, rs.err = rs.exitCode, rs.exitErr
	rs.mu.Unlock()
	rs.finished = true
	switch {
	case rs.err != nil:
		m.say(true, "openroute failed: %v", rs.err)
	case rs.preview && rs.code == 0:
		m.say(false, "preview of the %s prompt; nothing was sent", rs.kind)
	default:
		m.say(rs.code != 0, "%s", m.runSummary())
		if !rs.preview {
			m.reloadHistory()
		}
	}
	return nil
}

// exitMeaning explains openroute's exit codes.
func exitMeaning(code int, cancelled bool) string {
	switch code {
	case 0:
		return "done"
	case runner.ExitUsage:
		return "brief or config problem"
	case runner.ExitNoStatus:
		return "no STATUS report"
	case runner.ExitAllUnavailable:
		return "every backend was unavailable"
	case runner.ExitTimeout:
		return "time limit reached"
	case runner.ExitInterrupted:
		return "cancelled"
	case -1:
		if cancelled {
			return "cancelled"
		}
		return "killed"
	}
	return fmt.Sprintf("exit code %d", code)
}

// stdoutStatus is the STATUS the backend reported, or "".
func (rs *runState) stdoutStatus() string {
	var b strings.Builder
	for _, l := range rs.lines {
		if !l.stderr {
			b.WriteString(l.text + "\n")
		}
	}
	return brief.StatusOf(b.String())
}

func (m *Model) runSummary() string { return m.run.kind + ": " + m.run.result() }

// result is "exit N, meaning[, STATUS X] (time)".
func (rs *runState) result() string {
	s := fmt.Sprintf("exit %d, %s", rs.code, exitMeaning(rs.code, rs.cancelled))
	if st := rs.stdoutStatus(); st != "" {
		s += ", STATUS " + st
	}
	return s + fmt.Sprintf(" (%s)", rs.elapsed.Round(time.Second))
}

func styleRunLine(l runLine) string {
	t := l.text
	if !l.stderr {
		if st := brief.StatusOf(t); st == "DONE" {
			return sGood.Bold(true).Render(t)
		} else if st != "" {
			return sWarn.Bold(true).Render(t)
		}
		return t
	}
	switch {
	case strings.HasPrefix(t, "openroute: ") && strings.Contains(t, " -> "):
		return sTitle.Render(t)
	case strings.HasPrefix(t, "openroute: "), strings.HasPrefix(t, "warning: "):
		return sWarn.Render(t)
	case strings.Contains(t, " finished: STATUS DONE"):
		return sGood.Render(t)
	case strings.Contains(t, " finished: STATUS "):
		return sWarn.Render(t)
	}
	return sDim.Render(t)
}

func (m *Model) sizeRunView() {
	if m.run == nil {
		return
	}
	h := m.height - 7
	if h < 3 {
		h = 3
	}
	m.run.vp.SetWidth(m.width)
	m.run.vp.SetHeight(h)
}

func (m *Model) viewRun() string {
	if m.runView && m.run != nil {
		return m.viewRunOutput()
	}
	var b strings.Builder
	b.WriteString(sBold.Render("Brief") + "\n")
	if m.brief.empty() {
		b.WriteString(sDim.Render("  empty: press e to write one") + "\n")
	} else {
		for i, v := range m.brief.values() {
			v = strings.TrimSpace(v)
			if v == "" {
				if i != 1 {
					b.WriteString("  " + sWarn.Render(briefFields[i]+": missing") + "\n")
				}
				continue
			}
			first, more := v, 0
			if j := strings.Index(v, "\n"); j >= 0 {
				first, more = v[:j], strings.Count(v, "\n")
			}
			line := "  " + sBold.Render(briefFields[i]+":") + " " + first
			if more > 0 {
				line += sDim.Render(fmt.Sprintf("  (+%d lines)", more))
			}
			b.WriteString(line + "\n")
		}
	}
	b.WriteString("  " + m.briefSize() + "\n\n")

	var left strings.Builder
	left.WriteString(sBold.Render("Kind") + "\n")
	for i, k := range m.kinds {
		label := fmt.Sprintf("%-10s %s", k, m.cfg.Obj("kinds").Obj(k).Str("mode"))
		if i == m.runKindSel {
			left.WriteString(sTitle.Render("› "+label) + "\n")
		} else {
			left.WriteString("  " + label + "\n")
		}
	}
	var right strings.Builder
	k := m.runKind()
	right.WriteString(sBold.Render("Route for "+k) + sDim.Render("  (tried in order until one is available)") + "\n")
	for i, s := range configedit.Steps(m.cfg.Obj("kinds").Obj(k).Val("route")) {
		name := ojson.Str(s.Val("backend"))
		st, text := m.statusText(name)
		right.WriteString(fmt.Sprintf("  %d. %s  %s\n", i+1, configedit.StepString(s), statusStyle(st, text)))
	}
	b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, left.String(), "    ", right.String()) + "\n")
	if m.run != nil {
		what := "Last run"
		if m.run.preview {
			what = "Last preview"
		}
		state := "running " + m.run.elapsed.Round(time.Second).String()
		if m.run.finished {
			state = m.runSummary()
		}
		b.WriteString("\n" + sBold.Render(what) + "  " + state + sDim.Render("  (o to show)") + "\n")
	}
	return b.String()
}

func (m *Model) viewRunOutput() string {
	rs := m.run
	var head string
	switch {
	case rs.preview && !rs.finished:
		head = sBold.Render("Preview of the "+rs.kind+" prompt") + sDim.Render("  building…")
	case rs.preview:
		head = sBold.Render("Preview of the "+rs.kind+" prompt") + sDim.Render("  nothing was sent")
	case !rs.finished:
		state := "running"
		if rs.cancelled {
			state = "stopping"
		}
		head = sBold.Render(rs.kind+": "+rs.route) + "  " + sWarn.Render(fmt.Sprintf("%s %s", state, rs.elapsed.Round(time.Second)))
	default:
		st := sGood
		if rs.code != 0 {
			st = sBad
		}
		head = sBold.Render(rs.kind+": "+rs.route) + "  " + st.Render(rs.result())
	}
	return head + "\n\n" + rs.vp.View() + "\n"
}
