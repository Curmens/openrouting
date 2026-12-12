package tui

// The Run tab: write a brief, pick a kind, preview the prompt, and run it.
// Runs go through `openroute run KIND` in a child process, so they behave
// exactly like scripted runs (same checks, fallbacks, exit codes and ledger
// line); the TUI shows the child's output as it arrives.

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"

	"openrouting/internal/brief"
	"openrouting/internal/configedit"
	"openrouting/internal/ojson"
	"openrouting/internal/runproc"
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

// runState holds the TUI state of one child run or prompt preview.
type runState struct {
	id      int
	kind    string
	route   string
	preview bool
	proc    *runproc.Proc

	lines     []runproc.Line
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

// Keep the run active until the final poll has consumed its output.
func (rs *runState) running() bool { return rs != nil && rs.proc != nil && !rs.finished }

// interrupt asks the child to stop: it stops its backend and exits 130.
func (rs *runState) interrupt() {
	if rs.running() {
		rs.proc.Interrupt()
		rs.cancelled = rs.proc.Cancelled()
	}
}

// stop interrupts the child and waits up to d for it, then kills it.
func (rs *runState) stop(d time.Duration) {
	if rs.running() {
		rs.proc.Stop(d)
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
	var proc *runproc.Proc
	if err == nil {
		proc, err = runproc.Start(cmd, m.brief.text())
	}
	if err != nil {
		m.say(true, "could not start openroute: %v", err)
		return nil
	}
	m.runSeq++
	rs := &runState{id: m.runSeq, kind: kind, preview: preview, proc: proc,
		route: routeLine(configedit.Steps(m.cfg.Obj("kinds").Obj(kind).Val("route"))), vp: viewport.New()}
	rs.vp.SoftWrap = true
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
	lines, exited := rs.proc.Take()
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
	rs.elapsed = rs.proc.Elapsed()
	if !exited {
		return pollRun(rs.id)
	}
	rs.code, rs.err = rs.proc.Result()
	rs.cancelled = rs.proc.Cancelled()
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

func (m *Model) runSummary() string { return m.run.kind + ": " + m.run.result() }

// result is "exit N, meaning[, STATUS X] (time)".
func (rs *runState) result() string {
	s := fmt.Sprintf("exit %d, %s", rs.code, runproc.ExitMeaning(rs.code, rs.cancelled))
	if st := runproc.StatusOf(rs.lines); st != "" {
		s += ", STATUS " + st
	}
	return s + fmt.Sprintf(" (%s)", rs.elapsed.Round(time.Second))
}

func styleRunLine(l runproc.Line) string {
	t := l.Text
	if !l.Stderr {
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
