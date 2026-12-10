"""Per-project knowledge, kept centrally so projects never share memory.

Layout under ~/.openrouting/projects/<project-id>/:
  project.json   id, name, remote, known roots
  knowledge.md   curated facts: stack, conventions, commands, pitfalls (edit freely)
  memory.md      dated notes added with `openroute remember`
  config.json    optional per-project config overrides
  runs.jsonl     one line per routed run (backend, kind, status, tokens)

The project id comes from the git remote (so clones and worktrees of one repo
share knowledge), else from the repo or directory path.
"""
from __future__ import annotations

import datetime as _dt
import hashlib
import json
import os
import re
import subprocess
from dataclasses import dataclass
from pathlib import Path

from . import config

KNOWLEDGE_TEMPLATE = """# {name}

<!-- Project knowledge for routed tasks. Keep it short: it is added to every
brief for this project, capped at limits.knowledge_bytes. Lines inside HTML
comments are not sent. -->

## Stack

## Commands
<!-- build / test / lint commands, e.g. `go test ./...` -->

## Conventions

## Pitfalls
"""


def _git(args: list[str], cwd: Path) -> str | None:
    try:
        out = subprocess.run(
            ["git", *args], cwd=cwd, capture_output=True, text=True, timeout=10,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    return out.stdout.strip() if out.returncode == 0 and out.stdout.strip() else None


def normalize_remote(url: str) -> str:
    """git@github.com:me/app.git, https://github.com/me/app -> github.com/me/app"""
    url = url.strip()
    url = re.sub(r"\.git/?$", "", url)
    m = re.match(r"^[\w.-]+@([^:/]+):(.+)$", url)  # scp-like ssh
    if m:
        return f"{m.group(1)}/{m.group(2)}".lower()
    url = re.sub(r"^[a-z+]+://", "", url, flags=re.I)
    url = re.sub(r"^[^@/]+@", "", url)  # credentials or user@
    url = re.sub(r":\d+/", "/", url, count=1)  # port
    return url.strip("/").lower()


def slugify(text: str, limit: int = 60) -> str:
    slug = re.sub(r"[^A-Za-z0-9]+", "-", text).strip("-").lower()
    return slug[:limit].strip("-") or "project"


@dataclass
class Project:
    id: str
    name: str
    root: Path
    remote: str | None
    dir: Path

    @property
    def knowledge_path(self) -> Path:
        return self.dir / "knowledge.md"

    @property
    def memory_path(self) -> Path:
        return self.dir / "memory.md"

    @property
    def config_path(self) -> Path:
        return self.dir / "config.json"

    @property
    def runs_path(self) -> Path:
        return self.dir / "runs.jsonl"


def projects_dir() -> Path:
    return config.home() / "projects"


def identify(cwd: Path) -> tuple[str, str, Path, str | None]:
    """Return (id, name, root, remote) for the project containing cwd."""
    forced = os.environ.get("OPENROUTING_PROJECT")
    cwd = cwd.resolve()
    top = _git(["rev-parse", "--show-toplevel"], cwd)
    root = Path(top).resolve() if top else cwd
    if forced:
        return slugify(forced), forced, root, None
    remote = _git(["config", "--get", "remote.origin.url"], root) if top else None
    if remote:
        norm = normalize_remote(remote)
        name = norm.rsplit("/", 1)[-1]
        return slugify(norm), name, root, norm
    key = str(root).replace("\\", "/").lower()
    digest = hashlib.sha1(key.encode()).hexdigest()[:8]
    return f"{slugify(root.name, 40)}-{digest}", root.name, root, None


def resolve(cwd: Path, create: bool = True) -> Project:
    pid, name, root, remote = identify(cwd)
    pdir = projects_dir() / pid
    meta_path = pdir / "project.json"
    meta = {}
    if meta_path.exists():
        try:
            meta = json.loads(meta_path.read_text(encoding="utf-8"))
        except json.JSONDecodeError:
            meta = {}
    project = Project(pid, meta.get("name") or name, root, remote, pdir)
    if create:
        pdir.mkdir(parents=True, exist_ok=True)
        roots = meta.get("roots", [])
        if str(root) not in roots:
            roots.append(str(root))
        meta.update({"id": pid, "name": project.name, "remote": remote, "roots": roots})
        meta.setdefault("created", _dt.datetime.now().isoformat(timespec="seconds"))
        meta_path.write_text(json.dumps(meta, indent=2) + "\n", encoding="utf-8")
        if not project.knowledge_path.exists():
            project.knowledge_path.write_text(KNOWLEDGE_TEMPLATE.format(name=project.name), encoding="utf-8")
    return project


def list_projects() -> list[dict]:
    out = []
    base = projects_dir()
    if not base.exists():
        return out
    for meta_path in sorted(base.glob("*/project.json")):
        try:
            out.append(json.loads(meta_path.read_text(encoding="utf-8")))
        except json.JSONDecodeError:
            continue
    return out


def remember(project: Project, note: str) -> str:
    note = " ".join(note.split())
    if not note:
        raise ValueError("empty note")
    line = f"- {_dt.date.today().isoformat()}: {note}\n"
    with project.memory_path.open("a", encoding="utf-8") as fh:
        fh.write(line)
    return line.strip()


def _strip_comments(text: str) -> str:
    """Remove HTML comments, the H1 title and headings with nothing under them."""
    text = re.sub(r"<!--.*?-->", "", text, flags=re.S)
    lines = [ln.rstrip() for ln in text.splitlines()]

    def level(line: str) -> int:
        m = re.match(r"^(#{1,6})\s", line)
        return len(m.group(1)) if m else 0

    kept: list[str] = []
    for i, ln in enumerate(lines):
        lvl = level(ln)
        if lvl == 1:
            continue
        if lvl:
            nxt = next((l for l in lines[i + 1:] if l.strip()), "")
            if not nxt or (level(nxt) and level(nxt) <= lvl):
                continue
        kept.append(ln)
    return re.sub(r"\n{3,}", "\n\n", "\n".join(kept)).strip()


def knowledge_block(project: Project, max_bytes: int, notes: int) -> str:
    """Knowledge plus recent memory notes, trimmed to max_bytes. Empty if there is none."""
    body = ""
    if project.knowledge_path.exists():
        body = _strip_comments(project.knowledge_path.read_text(encoding="utf-8"))
    recent: list[str] = []
    if notes > 0 and project.memory_path.exists():
        recent = [l for l in project.memory_path.read_text(encoding="utf-8").splitlines() if l.strip()][-notes:]
    if not body and not recent:
        return ""
    text = f"## Project knowledge: {project.name}\n\n"
    if body:
        text += body + "\n"
    if recent:
        text += "\n### Recent notes\n" + "\n".join(recent) + "\n"
    raw = text.encode("utf-8")
    if len(raw) > max_bytes:
        cut = raw[: max(0, max_bytes - 60)].decode("utf-8", "ignore")
        cut = cut.rsplit("\n", 1)[0]
        text = cut + "\n[... project knowledge trimmed to limits.knowledge_bytes ...]\n"
    return text
