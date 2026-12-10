"""Configuration: built-in defaults, the global config file and per-project overrides.

Precedence (later wins): DEFAULT_CONFIG < ~/.openrouting/config.json
< ~/.openrouting/projects/<id>/config.json.  Dicts are merged key by key;
lists and scalars replace.
"""
from __future__ import annotations

import copy
import json
import os
from pathlib import Path
from typing import Any

# Placeholders inside backend command lists:
#   {model_args}  -> backend.model_args with {model} filled in, or nothing when no model is set
#   {mode_args}   -> backend.modes[<read|write>], or backend.agent_args with {agent}
#                    filled in when the route step sets "agent"
#   {prompt}      -> the full prompt (only when prompt_via == "arg")
#   {cwd}         -> the project directory
# A route step is {"backend": name} plus optional "model", "agent" (needs the
# backend's agent_args) and "env" (merged over the backend's env).
# A backend with "extends": NAME starts from a copy of backend NAME and merges
# its own keys over it, e.g. a second Claude account that only sets
# env.CLAUDE_CONFIG_DIR. A leading ~ in an env value means the home folder.
DEFAULT_CONFIG: dict[str, Any] = {
    "limits": {
        # Size of the brief the caller writes (Task/Context/...); split work rather than raise it.
        "max_brief_bytes": 10000,
        "warn_brief_bytes": 6000,
        # Project knowledge injected into each brief is capped separately.
        "knowledge_bytes": 2500,
        # Most recent `openroute remember` notes included with the knowledge.
        "memory_notes": 15,
        # Wall-clock limit per backend attempt, seconds.
        "ttl_seconds": 900,
    },
    "graph": {
        # Code-graph context from graphify (https://pypi.org/project/graphifyy/), local only.
        "enabled": True,
        "budget": 800,
    },
    "backends": {
        "claude": {
            "description": "Claude Code CLI (Claude subscription or API key)",
            "command": ["claude", "-p", "--output-format", "json", "{model_args}", "{mode_args}"],
            "model_args": ["--model", "{model}"],
            "modes": {
                "read": ["--allowedTools", "Read,Grep,Glob", "--disallowedTools", "Edit,Write,NotebookEdit,Bash"],
                "write": ["--permission-mode", "acceptEdits", "--allowedTools", "Read,Grep,Glob,Edit,Write,Bash"],
            },
            "prompt_via": "stdin",
            # "claude-json": parse {"result": ..., "usage": {...}} from --output-format json.
            "output": "claude-json",
            "limit_patterns": [
                "usage limit", "rate limit", "limit reached", "overloaded",
                "credit balance is too low", "please run /login", "invalid api key",
                "failed to authenticate", "claude auth login", "not logged in",
                # Claude Code 2.x: "You've hit your session limit · resets ...", also weekly/model limits.
                "you've hit your", "out of extra usage",
            ],
        },
        "codex": {
            "description": "OpenAI Codex CLI (ChatGPT subscription or API key)",
            "command": ["codex", "exec", "--skip-git-repo-check", "{model_args}", "{mode_args}", "-"],
            "model_args": ["-m", "{model}"],
            "modes": {
                "read": ["--sandbox", "read-only"],
                "write": ["--sandbox", "workspace-write"],
            },
            "prompt_via": "stdin",
            "output": "text",
            "usage_regex": "tokens used:?\\s*([0-9][0-9,]*)",
            "limit_patterns": [
                "usage limit", "rate limit", "quota", "try again in", "please log in",
                "not logged in", "401 unauthorized",
            ],
        },
        "opencode": {
            "description": "opencode CLI (any provider configured in opencode)",
            "command": ["opencode", "run", "--pure", "{model_args}", "{mode_args}", "--dir", "{cwd}", "{prompt}"],
            "model_args": ["-m", "{model}"],
            "modes": {
                "read": ["--agent", "plan"],
                "write": ["--agent", "build"],
            },
            # A route step's "agent" replaces the mode args with these.
            "agent_args": ["--agent", "{agent}"],
            "prompt_via": "arg",
            "output": "text",
            "limit_patterns": [
                "rate limit", "quota", "insufficient", "unauthorized",
                "incorrect api key", "invalid api key",
            ],
        },
    },
    # Each kind: mode (read: may not edit or run commands; write: may), the
    # ordered route (first entry is tried first; later ones are fallbacks
    # used only when an earlier one is missing, unauthenticated or out of
    # quota), and whether graphify context is appended.
    "kinds": {
        "review": {
            "description": "Review a diff, branch or files for bugs, security and performance",
            "mode": "read",
            "route": [{"backend": "codex"}, {"backend": "claude", "model": "opus"}],
            "graph": False,
        },
        "architect": {
            "description": "Design, architecture and trade-off advice; read-only analysis",
            "mode": "read",
            "route": [{"backend": "claude", "model": "opus"}, {"backend": "codex"}],
            "graph": True,
        },
        "code": {
            "description": "Implement a change, fix a bug, write tests (edits files, runs commands)",
            "mode": "write",
            "route": [{"backend": "codex"}, {"backend": "claude", "model": "sonnet"}],
            "graph": False,
        },
        "debug": {
            "description": "Investigate a failure by running commands; may fix it",
            "mode": "write",
            "route": [{"backend": "claude", "model": "sonnet"}, {"backend": "codex"}],
            "graph": False,
        },
    },
}


def home() -> Path:
    return Path(os.environ.get("OPENROUTING_HOME") or Path.home() / ".openrouting")


def global_config_path() -> Path:
    return home() / "config.json"


def deep_merge(base: dict, override: dict) -> dict:
    out = copy.deepcopy(base)
    for key, value in override.items():
        if key.startswith("$"):
            continue  # "$comment" etc.
        if isinstance(value, dict) and isinstance(out.get(key), dict):
            out[key] = deep_merge(out[key], value)
        else:
            out[key] = copy.deepcopy(value)
    return out


class ConfigError(Exception):
    pass


def read_json(path: Path) -> dict:
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {}
    except json.JSONDecodeError as exc:
        raise ConfigError(f"{path} is not valid JSON: {exc}") from exc
    if not isinstance(data, dict):
        raise ConfigError(f"{path} must hold a JSON object")
    return data


def load(project_config: Path | None = None) -> dict:
    cfg = deep_merge(DEFAULT_CONFIG, read_json(global_config_path()))
    if project_config is not None:
        cfg = deep_merge(cfg, read_json(project_config))
    cfg["backends"] = resolve_extends(cfg.get("backends", {}))
    validate(cfg)
    return cfg


def resolve_extends(backends: dict) -> dict:
    """Build each backend that has "extends": NAME from a copy of backend NAME
    with its own keys merged over it. Runs after all config layers are merged."""
    done: dict[str, Any] = {}

    def resolve(name: str, chain: list[str]) -> Any:
        if name in done:
            return done[name]
        if name in chain:
            raise ConfigError(f"backend '{chain[0]}': extends loop ({' -> '.join(chain + [name])})")
        b = backends[name]
        base = b.get("extends") if isinstance(b, dict) else None
        if base is None:
            done[name] = b
            return b
        if not isinstance(base, str):
            raise ConfigError(f"backend '{name}': extends must be a backend name")
        if not isinstance(backends.get(base), dict):
            raise ConfigError(f"backend '{name}': extends unknown backend '{base}'")
        done[name] = deep_merge(resolve(base, chain + [name]), b)
        return done[name]

    return {name: resolve(name, []) for name in backends}


def validate(cfg: dict) -> None:
    backends = cfg.get("backends", {})
    for name, kind in cfg.get("kinds", {}).items():
        if kind.get("mode") not in ("read", "write"):
            raise ConfigError(f"kind '{name}': mode must be 'read' or 'write'")
        route = kind.get("route")
        if not route:
            raise ConfigError(f"kind '{name}': route is empty")
        for step in route:
            if step.get("backend") not in backends:
                raise ConfigError(f"kind '{name}': unknown backend '{step.get('backend')}'")
            if "agent" in step:
                if not isinstance(step["agent"], str) or not step["agent"]:
                    raise ConfigError(f"kind '{name}': a route step's agent must be a non-empty string")
                if not backends[step["backend"]].get("agent_args"):
                    raise ConfigError(f"kind '{name}': backend '{step['backend']}' has no agent_args, "
                                      "so its route step cannot set agent")
            if "env" in step and not isinstance(step["env"], dict):
                raise ConfigError(f"kind '{name}': a route step's env must be an object")
    for name, b in backends.items():
        if not b.get("command"):
            raise ConfigError(f"backend '{name}': command is empty")
        if b.get("prompt_via", "stdin") not in ("stdin", "arg"):
            raise ConfigError(f"backend '{name}': prompt_via must be 'stdin' or 'arg'")
        if b.get("prompt_via") == "arg" and "{prompt}" not in b["command"]:
            raise ConfigError(f"backend '{name}': prompt_via 'arg' needs a {{prompt}} entry in command")


STARTER_GLOBAL = {
    "$comment": (
        "Overrides for openrouting's built-in defaults (see `openroute config --defaults`). "
        "Dicts merge, lists replace. Per-project overrides go in the project's config.json "
        "(`openroute project path`)."
    ),
    "kinds": {
        "review": {"route": [{"backend": "codex"}, {"backend": "claude", "model": "opus"}]},
        "architect": {"route": [{"backend": "claude", "model": "opus"}, {"backend": "codex"}]},
        "code": {"route": [{"backend": "codex"}, {"backend": "claude", "model": "sonnet"}]},
        "debug": {"route": [{"backend": "claude", "model": "sonnet"}, {"backend": "codex"}]},
    },
}
