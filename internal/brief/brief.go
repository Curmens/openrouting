// Package brief validates briefs and assembles the prompt.
package brief

import (
	"fmt"
	"regexp"
	"strings"

	"openrouting/internal/py"
)

// RequiredFields must each start a line of the brief.
var RequiredFields = []string{"Task", "Done when", "Budget", "Evidence required"}

// Preamble goes before every brief; {mode_rule} is filled in by Assemble.
const Preamble = `You are running non-interactively on behalf of another coding agent. Nobody can answer questions or approve plans; do not ask for clarification.

Rules for this run:
- Do only the Task. Do not expand scope, refactor unrelated code or add extras.
- Stop as soon as the 'Done when' condition is met. Do not keep polishing.
- Respect the Budget. If you have used it up without meeting 'Done when', stop and report the blockers instead of continuing.
- Evidence before claims: check a file exists before editing it, run the relevant command before claiming it passes, and cite file:line for findings. Never say something is verified, fixed or passing without showing the evidence.
- Use only the context given plus files you need to read; do not explore the repository broadly.
- Keep your own context small: find code with grep or glob first, then read only the line ranges you need (about 150 lines at a time). Never read whole large files, generated files or vendored code, and do not re-read a file you already have.
- Keep command output short: pipe it through tail or grep, and run focused tests before the wider suite.
- Do not spawn subagents, do not run ` + "`openroute`" + `, and do not hand work to other agents.
- Never guess. If a type, function, file path or behaviour is not in the brief or in a file you have read, read its definition; if you cannot, stop with STATUS: BLOCKED and name what is missing.
- Do not commit, push or rewrite git history; leave changes in the working tree.
- Project knowledge below is background from earlier work on this project. Prefer it over assumptions, but the code wins when they disagree; say so under ASSUMPTIONS.{mode_rule}

End with exactly this report:
STATUS: DONE | BLOCKED | BUDGET_EXHAUSTED
EVIDENCE: the outputs, diffs or file:line citations named in 'Evidence required'
ASSUMPTIONS: any assumptions you made, or none
BLOCKERS: what stopped you, or none`

// ReadRule is added to the preamble for read-only kinds.
const ReadRule = "\n- This is a read-only run: do not edit files or run commands that change anything."

const sp = "[" + py.SpaceClass + "]"
const nsp = "[^" + py.SpaceClass + "]"

var statusRE = regexp.MustCompile("(?im)^[^A-Za-z0-9]*STATUS[^A-Za-z0-9:]*:[" + py.SpaceClass + "*_`]*(DONE|BLOCKED|BUDGET_EXHAUSTED)")

var fieldREs = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(RequiredFields))
	for i, f := range RequiredFields {
		out[i] = regexp.MustCompile("(?im)^" + sp + "*" + regexp.QuoteMeta(f) + sp + "*:" + sp + "*" + nsp)
	}
	return out
}()

// Error means the brief cannot be used.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

// MissingFields lists required fields the brief lacks, as "Field:".
func MissingFields(brief string) []string {
	var missing []string
	for i, f := range RequiredFields {
		if !fieldREs[i].MatchString(brief) {
			missing = append(missing, f+":")
		}
	}
	return missing
}

// Check returns warnings, or an *Error when the brief is unusable.
func Check(brief string, maxBytes, warnBytes int64) ([]string, error) {
	if py.Strip(brief) == "" {
		return nil, &Error{"empty brief"}
	}
	if missing := MissingFields(brief); len(missing) > 0 {
		return nil, &Error{"brief is missing " + strings.Join(missing, " ") +
			"\n  Required lines: Task: / Done when: / Budget: / Evidence required:  (Context: optional)"}
	}
	size := int64(len(brief))
	if size > maxBytes {
		return nil, &Error{fmt.Sprintf("brief is %d bytes (limit %d); split the task or trim Context "+
			"to file:line pointers and short excerpts", size, maxBytes)}
	}
	var warnings []string
	if size > warnBytes {
		warnings = append(warnings, fmt.Sprintf("brief is %d bytes (aim for under %d); consider splitting the task", size, warnBytes))
	}
	return warnings, nil
}

// Assemble builds the prompt from the preamble, knowledge, brief and graph context.
func Assemble(brief, mode, knowledge, graph string) string {
	rule := ""
	if mode == "read" {
		rule = ReadRule
	}
	parts := []string{strings.ReplaceAll(Preamble, "{mode_rule}", rule)}
	if k := py.Strip(knowledge); k != "" {
		parts = append(parts, k)
	}
	parts = append(parts, "## Brief\n\n"+py.Strip(brief))
	if g := py.Strip(graph); g != "" {
		parts = append(parts, g)
	}
	return strings.Join(parts, "\n\n") + "\n"
}

// StatusOf returns DONE, BLOCKED or BUDGET_EXHAUSTED from the report, or "".
func StatusOf(text string) string {
	m := statusRE.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return strings.ToUpper(m[1])
}
