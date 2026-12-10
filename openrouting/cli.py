"""openroute: route coding tasks to the agent CLIs you subscribe to (claude, codex, opencode, ...)."""
from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
import sys
from collections import defaultdict
from pathlib import Path

from . import __version__, brief as brief_mod, config, graph, projects, runner


def _err(msg: str) -> None:
    print(f"openroute: {msg}", file=sys.stderr)


def _project_and_config(cwd: Path, create: bool = True) -> tuple[projects.Project, dict]:
    project = projects.resolve(cwd, create=create)
    return project, config.load(project.config_path)


# ---------------------------------------------------------------- commands

def cmd_init(args) -> int:
    path = config.global_config_path()
    if path.exists() and not args.force:
        print(f"{path} already exists (use --force to overwrite)")
    else:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(config.STARTER_GLOBAL, indent=2) + "\n", encoding="utf-8")
        print(f"wrote {path}")
    project = projects.resolve(Path(args.cwd))
    print(f"project: {project.id}  ({project.dir})")
    print("next: `openroute doctor` to check the backends, then edit "
          f"{project.knowledge_path} with this project's stack and commands")
    return 0


def _version(exe: str) -> str:
    try:
        out = subprocess.run([exe, "--version"], capture_output=True, text=True, timeout=20,
                             encoding="utf-8", errors="replace")
    except (OSError, subprocess.TimeoutExpired):
        return "(no version)"
    text = (out.stdout or out.stderr).strip().splitlines()
    return text[0][:80] if text else "(no version)"


def cmd_doctor(args) -> int:
    ok = True
    print(f"openroute {__version__}   home: {config.home()}")
    try:
        project, cfg = _project_and_config(Path(args.cwd), create=False)
    except config.ConfigError as exc:
        print(f"[FAIL] config: {exc}")
        return 1
    print(f"[ ok ] config valid ({config.global_config_path()})")
    print(f"       project: {project.id}  root: {project.root}")
    used = {s["backend"] for k in cfg["kinds"].values() for s in k["route"]}
    for name, b in cfg["backends"].items():
        exe = shutil.which(b["command"][0])
        tag = "used" if name in used else "unused"
        if exe:
            print(f"[ ok ] backend {name} ({tag}): {exe}  {_version(exe)}")
        else:
            mark = "FAIL" if name in used else "skip"
            ok = ok and name not in used
            print(f"[{mark}] backend {name} ({tag}): '{b['command'][0]}' not on PATH")
    for kname, k in cfg["kinds"].items():
        avail = [s["backend"] for s in k["route"] if shutil.which(cfg["backends"][s["backend"]]["command"][0])]
        if not avail:
            ok = False
            print(f"[FAIL] kind {kname}: no backend in its route is installed")
    if cfg["graph"].get("enabled"):
        if shutil.which("graphify"):
            print("[ ok ] graphify installed")
        else:
            print("[skip] graphify not installed: architect briefs go without graph context "
                  "(pip install graphifyy)")
    print("note: login and quota are only checked when a run starts; a backend that is out of "
          "quota falls back to the next one in the route.")
    return 0 if ok else 1


def _route_text(route: list[dict]) -> str:
    return " -> ".join(s["backend"] + (f"({d})" if (d := runner.step_detail(s)) else "") for s in route)


def cmd_kinds(args) -> int:
    _, cfg = _project_and_config(Path(args.cwd), create=False)
    for name, k in cfg["kinds"].items():
        route = _route_text(k["route"])
        g = " +graph" if k.get("graph") else ""
        print(f"{name:<10} {k['mode']:<5} {route}{g}")
        if k.get("description"):
            print(f"{'':<10} {k['description']}")
    return 0


def cmd_config(args) -> int:
    if args.defaults:
        data = config.DEFAULT_CONFIG
    else:
        _, data = _project_and_config(Path(args.cwd), create=False)
    print(json.dumps(data, indent=2))
    return 0


def _read_brief(arg: str | None) -> str:
    if arg and arg != "-":
        p = Path(arg)
        if p.is_file():
            return p.read_text(encoding="utf-8")
        return arg
    if sys.stdin.isatty():
        raise brief_mod.BriefError("no brief: pass it as an argument, a file path, or on stdin")
    return sys.stdin.buffer.read().decode("utf-8", "replace")


def cmd_run(args) -> int:
    depth = runner.current_depth()
    if depth > 0:
        _err("refusing to route from inside a routed run (OPENROUTING_DEPTH is set)")
        return runner.EXIT_USAGE
    cwd = Path(args.cwd).resolve()
    try:
        project, cfg = _project_and_config(cwd)
    except config.ConfigError as exc:
        _err(str(exc))
        return runner.EXIT_USAGE
    if args.kind not in cfg["kinds"]:
        _err(f"unknown kind '{args.kind}' (known: {', '.join(cfg['kinds'])})")
        return runner.EXIT_USAGE
    kind = cfg["kinds"][args.kind]
    limits = cfg["limits"]
    try:
        text = _read_brief(args.brief)
        for w in brief_mod.check(text, limits["max_brief_bytes"], limits["warn_brief_bytes"]):
            _err("warning: " + w)
    except brief_mod.BriefError as exc:
        _err(str(exc))
        return runner.EXIT_USAGE

    if args.backend:
        if args.backend not in cfg["backends"]:
            _err(f"unknown backend '{args.backend}' (known: {', '.join(cfg['backends'])})")
            return runner.EXIT_USAGE
        # Keep the agent and env of the kind's own step for this backend, if it has one.
        same = next((s for s in kind["route"] if s["backend"] == args.backend), {})
        model = args.model if args.model is not None else same.get("model")
        route = [{**same, "backend": args.backend, "model": model}]
    else:
        route = [dict(s) for s in kind["route"]]
        if args.model:
            route[0]["model"] = args.model

    knowledge = "" if args.no_knowledge else projects.knowledge_block(
        project, limits["knowledge_bytes"], limits["memory_notes"])
    graph_text = ""
    if kind.get("graph") and cfg["graph"].get("enabled") and not args.no_graph:
        graph_text, problem = graph.context(graph.question_from_brief(text), cwd, cfg["graph"]["budget"])
        if problem:
            _err(f"no graph context: {problem}")
    prompt = brief_mod.assemble(text, kind["mode"], knowledge, graph_text)

    if args.dry_run:
        route_s = _route_text(route)
        print(f"# project: {project.id}\n# kind: {args.kind} [{kind['mode']}]\n# route: {route_s}")
        print(f"# prompt: {len(prompt.encode('utf-8'))} bytes\n")
        print(prompt)
        return 0

    ttl = args.ttl or limits["ttl_seconds"]
    code, attempts = runner.run(cfg, args.kind, prompt, cwd, route, ttl)
    last = attempts[-1]
    if cfg["backends"][last.backend].get("output", "text") != "text" and last.text:
        print(last.text.rstrip())
    if last.outcome in ("timeout", "no_status", "missing", "unavailable", "failed") and last.reason:
        _err(last.reason)
    if last.outcome == "done":
        tok = ", ".join(f"{k}={v}" for k, v in last.tokens.items())
        _err(f"{last.backend} finished: STATUS {last.status} in {last.seconds}s" + (f" ({tok})" if tok else ""))
    entry = runner.ledger_entry(args.kind, attempts, len(text.encode("utf-8")), len(prompt.encode("utf-8")), code)
    try:
        with project.runs_path.open("a", encoding="utf-8") as fh:
            fh.write(json.dumps(entry) + "\n")
    except OSError as exc:
        _err(f"could not write the run ledger: {exc}")
    return code


def _load_runs(paths: list[Path]) -> list[dict]:
    runs = []
    for p in paths:
        if not p.exists():
            continue
        for line in p.read_text(encoding="utf-8").splitlines():
            try:
                runs.append(json.loads(line))
            except json.JSONDecodeError:
                continue
    return runs


def cmd_stats(args) -> int:
    if args.all:
        paths = sorted(projects.projects_dir().glob("*/runs.jsonl"))
        scope = "all projects"
    else:
        project = projects.resolve(Path(args.cwd), create=False)
        paths = [project.runs_path]
        scope = project.id
    runs = _load_runs(paths)
    if not runs:
        print(f"no routed runs yet ({scope})")
        return 0
    groups: dict = defaultdict(lambda: {"runs": 0, "done": 0, "seconds": 0.0, "tokens": defaultdict(float)})
    for r in runs:
        g = groups[(r.get("backend"), r.get("kind"))]
        g["runs"] += 1
        g["done"] += r.get("status") == "DONE"
        g["seconds"] += r.get("seconds") or 0
        for k, v in (r.get("tokens") or {}).items():
            if isinstance(v, (int, float)):
                g["tokens"][k] += v
    fallbacks = sum(1 for r in runs if r.get("fallbacks"))
    print(f"{len(runs)} runs ({scope}); {fallbacks} used a fallback")
    print(f"{'backend':<10} {'kind':<10} {'runs':>5} {'DONE':>5} {'minutes':>8}  tokens")
    for (b, k), g in sorted(groups.items(), key=lambda x: (str(x[0][0]), str(x[0][1]))):
        tok = ", ".join(f"{n}={int(v) if n != 'cost_usd' else round(v, 2)}" for n, v in g["tokens"].items())
        print(f"{str(b):<10} {str(k):<10} {g['runs']:>5} {g['done']:>5} {g['seconds'] / 60:>8.1f}  {tok}")
    return 0


def cmd_project(args) -> int:
    if args.action == "list":
        items = projects.list_projects()
        if not items:
            print("no projects yet")
        for meta in items:
            print(f"{meta.get('id'):<45} {meta.get('remote') or (meta.get('roots') or [''])[0]}")
        return 0
    project = projects.resolve(Path(args.cwd))
    if args.action == "path":
        print(project.dir)
        return 0
    print(f"id:        {project.id}\nname:      {project.name}\nroot:      {project.root}")
    print(f"remote:    {project.remote or '-'}\nfolder:    {project.dir}")
    print(f"knowledge: {project.knowledge_path}\nmemory:    {project.memory_path}")
    print(f"config:    {project.config_path}{'' if project.config_path.exists() else ' (none)'}")
    return 0


def cmd_remember(args) -> int:
    project = projects.resolve(Path(args.cwd))
    try:
        line = projects.remember(project, " ".join(args.text))
    except ValueError as exc:
        _err(str(exc))
        return runner.EXIT_USAGE
    print(f"{project.id}: {line}")
    return 0


def cmd_knowledge(args) -> int:
    project, cfg = _project_and_config(Path(args.cwd))
    lim = cfg["limits"]
    text = projects.knowledge_block(project, lim["knowledge_bytes"], lim["memory_notes"])
    print(text or f"(no project knowledge yet: edit {project.knowledge_path} or use `openroute remember`)")
    return 0


INSTRUCTIONS = """\
## Routing tasks with openroute

Hand self-contained work to other agent CLIs with `openroute`, run from the project directory.
It picks the backend by task kind and falls back to the next one when a backend is missing or out of quota.
`openroute kinds` lists the kinds and routes on this machine.

| Kind | Use for | Mode |
|---|---|---|
{rows}

Brief format (the routed agent sees none of this conversation; briefs without the first four lines are refused):
```
Task: one clear goal
Done when: observable exit condition, e.g. "pytest tests/test_api.py passes"
Budget: e.g. "at most 3 fix attempts; read at most 5 files"
Evidence required: e.g. test output, the final diff, file:line citations
Context: only what this step needs: file:line pointers, exact signatures, the error or diff
```
Pass it on stdin with a quoted heredoc: `openroute run code <<'BRIEF'` ... `BRIEF`.

- Keep briefs under {warn} bytes (refused above {max}). Split large work into several briefs.
- Project knowledge for this repo is added automatically. Record durable facts with
  `openroute remember "..."`; never put another project's details in a brief.
- Each run ends with `STATUS: DONE | BLOCKED | BUDGET_EXHAUSTED`. Exit codes: 0 done, 2 bad brief,
  3 no STATUS report, 4 no backend available, 124 time limit ({ttl}s; set `--ttl` lower for small tasks).
- Read-only kinds cannot run git: put the diff in Context.
- After a write run, check `git diff` and run the tests yourself before reporting it done; treat review and
  architecture output as advice to verify.
- Keep commits, pushes, secrets and deployments for yourself; routed agents are told not to do them.
"""


def cmd_instructions(args) -> int:
    _, cfg = _project_and_config(Path(args.cwd), create=False)
    rows = "\n".join(
        f"| `openroute run {n}` | {k.get('description', '')} | {k['mode']} |" for n, k in cfg["kinds"].items()
    )
    lim = cfg["limits"]
    print(INSTRUCTIONS.format(rows=rows, warn=lim["warn_brief_bytes"], max=lim["max_brief_bytes"],
                              ttl=lim["ttl_seconds"]), end="")
    return 0


# ---------------------------------------------------------------- parser

def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(prog="openroute", description=__doc__)
    p.add_argument("--version", action="version", version=f"openroute {__version__}")
    p.add_argument("-C", "--cwd", default=os.getcwd(), help="project directory (default: current)")
    sub = p.add_subparsers(dest="command", required=True)

    s = sub.add_parser("init", help="write a starter global config and register this project")
    s.add_argument("--force", action="store_true")
    s.set_defaults(func=cmd_init)

    sub.add_parser("doctor", help="check config, backends and graphify").set_defaults(func=cmd_doctor)
    sub.add_parser("kinds", help="list task kinds and their routes").set_defaults(func=cmd_kinds)

    s = sub.add_parser("config", help="print the effective config for this project")
    s.add_argument("--defaults", action="store_true", help="print the built-in defaults instead")
    s.set_defaults(func=cmd_config)

    s = sub.add_parser("run", help="route a brief to a backend")
    s.add_argument("kind")
    s.add_argument("brief", nargs="?", help="brief text, a file path, or - for stdin (default: stdin)")
    s.add_argument("--backend", help="use only this backend (no fallback)")
    s.add_argument("--model", help="model for the backend (default: from the route)")
    s.add_argument("--ttl", type=int, help="time limit per attempt, seconds")
    s.add_argument("--dry-run", action="store_true", help="print the assembled prompt; run nothing")
    s.add_argument("--no-knowledge", action="store_true", help="leave out project knowledge")
    s.add_argument("--no-graph", action="store_true", help="leave out graphify context")
    s.set_defaults(func=cmd_run)

    s = sub.add_parser("stats", help="runs, outcomes and tokens per backend")
    s.add_argument("--all", action="store_true", help="all projects")
    s.set_defaults(func=cmd_stats)

    s = sub.add_parser("project", help="show this project's id and knowledge folder")
    s.add_argument("action", nargs="?", default="show", choices=["show", "path", "list"])
    s.set_defaults(func=cmd_project)

    s = sub.add_parser("remember", help="add a dated note to this project's memory")
    s.add_argument("text", nargs="+")
    s.set_defaults(func=cmd_remember)

    sub.add_parser("knowledge", help="print the knowledge block sent with briefs").set_defaults(func=cmd_knowledge)
    sub.add_parser("instructions", help="print routing instructions for CLAUDE.md / AGENTS.md").set_defaults(
        func=cmd_instructions)
    return p


def main(argv: list[str] | None = None) -> int:
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.reconfigure(encoding="utf-8", errors="replace")  # type: ignore[attr-defined]
        except (AttributeError, ValueError):
            pass
    args = build_parser().parse_args(argv)
    try:
        return args.func(args)
    except config.ConfigError as exc:
        _err(str(exc))
        return runner.EXIT_USAGE
    except KeyboardInterrupt:
        return 130
