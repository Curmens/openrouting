"""Brief validation and prompt assembly."""
from __future__ import annotations

import re

REQUIRED_FIELDS = ("Task", "Done when", "Budget", "Evidence required")

PREAMBLE = """You are running non-interactively on behalf of another coding agent. Nobody can answer questions or approve plans; do not ask for clarification.

Rules for this run:
- Do only the Task. Do not expand scope, refactor unrelated code or add extras.
- Stop as soon as the 'Done when' condition is met. Do not keep polishing.
- Respect the Budget. If you have used it up without meeting 'Done when', stop and report the blockers instead of continuing.
- Evidence before claims: check a file exists before editing it, run the relevant command before claiming it passes, and cite file:line for findings. Never say something is verified, fixed or passing without showing the evidence.
- Use only the context given plus files you need to read; do not explore the repository broadly.
- Keep your own context small: find code with grep or glob first, then read only the line ranges you need (about 150 lines at a time). Never read whole large files, generated files or vendored code, and do not re-read a file you already have.
- Keep command output short: pipe it through tail or grep, and run focused tests before the wider suite.
- Do not spawn subagents, do not run `openroute`, and do not hand work to other agents.
- Never guess. If a type, function, file path or behaviour is not in the brief or in a file you have read, read its definition; if you cannot, stop with STATUS: BLOCKED and name what is missing.
- Do not commit, push or rewrite git history; leave changes in the working tree.
- Project knowledge below is background from earlier work on this project. Prefer it over assumptions, but the code wins when they disagree; say so under ASSUMPTIONS.{mode_rule}

End with exactly this report:
STATUS: DONE | BLOCKED | BUDGET_EXHAUSTED
EVIDENCE: the outputs, diffs or file:line citations named in 'Evidence required'
ASSUMPTIONS: any assumptions you made, or none
BLOCKERS: what stopped you, or none"""

READ_RULE = "\n- This is a read-only run: do not edit files or run commands that change anything."

STATUS_RE = re.compile(r"^[^A-Za-z0-9]*STATUS[^A-Za-z0-9:]*:[\s*_`]*(DONE|BLOCKED|BUDGET_EXHAUSTED)", re.M | re.I)


class BriefError(Exception):
    pass


def missing_fields(brief: str) -> list[str]:
    missing = []
    for field in REQUIRED_FIELDS:
        pattern = rf"^\s*{re.escape(field)}\s*:\s*\S"
        if not re.search(pattern, brief, re.I | re.M):
            missing.append(field + ":")
    return missing


def check(brief: str, max_bytes: int, warn_bytes: int) -> list[str]:
    """Raise BriefError when the brief is unusable; return warnings otherwise."""
    if not brief.strip():
        raise BriefError("empty brief")
    missing = missing_fields(brief)
    if missing:
        raise BriefError(
            "brief is missing " + " ".join(missing)
            + "\n  Required lines: Task: / Done when: / Budget: / Evidence required:  (Context: optional)"
        )
    size = len(brief.encode("utf-8"))
    if size > max_bytes:
        raise BriefError(
            f"brief is {size} bytes (limit {max_bytes}); split the task or trim Context "
            "to file:line pointers and short excerpts"
        )
    warnings = []
    if size > warn_bytes:
        warnings.append(f"brief is {size} bytes (aim for under {warn_bytes}); consider splitting the task")
    return warnings


def assemble(brief: str, mode: str, knowledge: str = "", graph: str = "") -> str:
    parts = [PREAMBLE.replace("{mode_rule}", READ_RULE if mode == "read" else "")]
    if knowledge.strip():
        parts.append(knowledge.strip())
    parts.append("## Brief\n\n" + brief.strip())
    if graph.strip():
        parts.append(graph.strip())
    return "\n\n".join(parts) + "\n"


def status_of(text: str) -> str | None:
    m = STATUS_RE.search(text or "")
    return m.group(1).upper() if m else None
