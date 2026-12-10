"""Code-graph context from graphify, run locally (no model, no network).

On first use it builds graphify-out/ at the repo root and keeps it out of git
through .git/info/exclude; later runs refresh it. A graph the repo commits is
queried as it is and never rewritten. Any failure returns "" with a reason, so
the brief simply goes without graph context.
"""
from __future__ import annotations

import os
import shutil
import subprocess
from pathlib import Path

HEADER = "## Code graph (partial; verify in the files)"


def _run(argv: list[str], cwd: Path, env: dict, timeout: int = 300) -> subprocess.CompletedProcess:
    return subprocess.run(argv, cwd=cwd, env=env, capture_output=True, text=True,
                          encoding="utf-8", errors="replace", timeout=timeout)


def context(question: str, cwd: Path, budget: int) -> tuple[str, str]:
    """Return (section, problem). section is "" when there is no graph context."""
    if not question.strip():
        return "", "no question for the graph query"
    exe = shutil.which("graphify")
    if not exe:
        return "", "graphify is not installed (pip install graphifyy)"
    git = shutil.which("git")
    if not git:
        return "", "git is not installed"
    top = _run([git, "rev-parse", "--show-toplevel"], cwd, dict(os.environ), 30)
    if top.returncode != 0 or not top.stdout.strip():
        return "", "not inside a Git repo"
    root = Path(top.stdout.strip())
    env = dict(os.environ, GRAPHIFY_BACKEND="none")  # never call an LLM
    try:
        tracked = _run([git, "ls-files", "--error-unmatch", "graphify-out/graph.json"], root, env, 30)
        if tracked.returncode != 0:
            ex = _run([git, "rev-parse", "--git-path", "info/exclude"], root, env, 30).stdout.strip()
            if ex:
                ex_path = (root / ex) if not Path(ex).is_absolute() else Path(ex)
                ex_path.parent.mkdir(parents=True, exist_ok=True)
                lines = ex_path.read_text(encoding="utf-8").splitlines() if ex_path.exists() else []
                if "graphify-out/" not in lines:
                    with ex_path.open("a", encoding="utf-8") as fh:
                        fh.write(("\n" if lines and lines[-1] else "") + "graphify-out/\n")
            if (root / "graphify-out" / "graph.json").exists():
                _run([exe, "update", "."], root, env)  # stale graph is still usable
            else:
                built = _run([exe, "extract", ".", "--code-only"], root, env)
                if built.returncode != 0:
                    return "", "graph build failed"
        q = _run([exe, "query", question, "--budget", str(budget)], root, env, 120)
    except subprocess.TimeoutExpired:
        return "", "graphify timed out"
    except OSError as exc:
        return "", f"graphify could not run: {exc}"
    if q.returncode != 0:
        return "", "graphify query failed"
    if not q.stdout.strip():
        return "", "graphify query returned nothing"
    return f"{HEADER}\n\n{q.stdout.strip()}\n", ""


def question_from_brief(brief: str) -> str:
    for line in brief.splitlines():
        if line.strip().lower().startswith("task:"):
            return line.split(":", 1)[1].strip()
    return ""
