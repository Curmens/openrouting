# openrouting

`openroute` hands a task to the agent CLIs you already pay for — Claude Code
(Claude subscription) and Codex (ChatGPT subscription), or opencode — chosen by
the **kind** of task, with a fallback list for when one is missing or out of
quota. Every run gets the same guard rails: a size-limited brief, a TTL, a
required `STATUS:` report, a run ledger, optional graphify code-graph context,
and **per-project knowledge** so notes about one repo never leak into another.

openroute is a single Go binary for Windows, macOS and Linux. A Python 3.10+
version also exists; it is frozen at 0.3.x and gets no new features, but it
reads and writes the same config, knowledge and run-log files.

## Install

You also need at least one agent CLI on your PATH and signed in:
[Claude Code](https://docs.anthropic.com/en/docs/claude-code),
[Codex](https://github.com/openai/codex) or [opencode](https://opencode.ai).

### Prebuilt binary (recommended)

Download from the [latest release](https://github.com/Curmens/openrouting/releases/latest).
Builds exist for Windows, Linux and macOS on x64 and ARM64; `SHA256SUMS.txt`
lists the checksums.

**Windows** (PowerShell; installs for your user, no admin needed):

```powershell
$dir = "$env:LOCALAPPDATA\Programs\openroute"
New-Item -ItemType Directory -Force $dir | Out-Null
Invoke-WebRequest https://github.com/Curmens/openrouting/releases/latest/download/openroute-windows-amd64.exe -OutFile "$dir\openroute.exe"
[Environment]::SetEnvironmentVariable("Path", [Environment]::GetEnvironmentVariable("Path", "User") + ";$dir", "User")
```

Open a new terminal so the PATH change takes effect. On an ARM PC use
`openroute-windows-arm64.exe`.

**macOS and Linux:**

```sh
os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m); case "$arch" in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; esac
curl -fsSL -o openroute "https://github.com/Curmens/openrouting/releases/latest/download/openroute-$os-$arch"
chmod +x openroute
sudo mv openroute /usr/local/bin/
```

### From source with Go

Go 1.27 or later:

```sh
git clone https://github.com/Curmens/openrouting.git
cd openrouting
go build -o openroute ./cmd/openroute    # openroute.exe on Windows
```

Then move the binary onto your PATH. (`go install github.com/...` does not work
yet, because the module is named `openrouting` rather than by its GitHub path.)

### With pip (frozen at 0.3.x)

The Python version has the features of 0.3.0 and no later ones. Python 3.10 or later:

```sh
pip install git+https://github.com/Curmens/openrouting.git@v0.3.0
```

### Shell completion

```sh
openroute completion zsh > "${fpath[1]}/_openroute"   # zsh; also bash, fish, powershell
```

`openroute completion --help` shows how to load it for each shell.

### First run

From inside a project you want to route tasks for:

```powershell
openroute init      # writes ~/.openrouting/config.json and registers this project
openroute doctor    # checks config, backends on PATH, routes, graphify
openroute kinds     # shows which backend each kind of task goes to
```

`doctor` exits 1 when a backend used by a route is not installed. Quota is
only discovered when a run starts; `openroute account list` shows which
logins are signed in.

## Interactive UI

In a terminal, `openroute` with no command (or `openroute tui`) opens a
keyboard-driven UI for the current project:

- **Overview**: the project, the config files in effect, each kind's route and
  where it is set, which CLIs are installed and how many logins are signed in.
- **Accounts**: every backend with its CLI, login folder and sign-in status.
  `a` adds an account (a form asks for the CLI, name, login folder, routes,
  model, and whether to save it globally or for this project only), `l` signs
  in (the CLI's own login runs in the terminal, then you come back), `t` sends
  a tiny read-only test brief, `d` removes one.
- **Routes**: pick a kind and edit its steps: `J`/`K` reorder, `a` add, `m`
  change the model, `d` remove. `p` switches between the global config and the
  project's; `w` saves after checking that the result loads, `u` discards.
- **Run**: `e` opens a form for the brief (Task, Context, Done when, Budget,
  Evidence required) with its size checked against the limits as you type.
  Pick a kind with the arrow keys to see its route and each backend's sign-in
  status. `p` previews the prompt (`run --dry-run`, nothing is sent); `enter`
  runs it, asking first for write-mode kinds. The output shows as it arrives,
  including each fallback and the final STATUS; `c` cancels, `esc` goes back
  and `o` shows the last output again. Each run goes through `openroute run`
  in a child process, so it is checked, routed and logged exactly like a
  scripted run.
- **History**: this project's runs, newest first, with the totals that
  `openroute stats` prints; `n` adds a memory note (`openroute remember`).
- **Help**: the keys, and the matching commands.

When stdin or stdout is not a terminal (scripts, agents), `openroute` alone
still prints a usage error and exits 2, and `openroute run` is unchanged.

## Running a task

A brief is plain text with four required fields:

```text
Task: add a --json flag to `openroute stats`
Done when: `openroute stats --json` prints valid JSON and tests pass
Budget: 3 attempts at the test suite
Evidence required: test output
Context: (optional) files, constraints, what you already tried
```

```powershell
openroute run code brief.txt            # brief from a file
Get-Content brief.txt | openroute run review
openroute run architect "Task: ...`nDone when: ...`nBudget: ...`nEvidence required: ..."
openroute run code brief.txt --dry-run  # print the assembled prompt, run nothing
openroute run code brief.txt --backend claude --model opus   # bypass the route
```

Other flags: `--ttl SECONDS`, `--no-knowledge`, `--no-graph`, `-C DIR` (act on
another project directory). `OPENROUTE_TTL` and `OPENROUTE_CWD` set defaults
for `--ttl` and `-C`; a flag on the command line wins. `openroute run --help`
lists everything.

### Kinds and fallback

| kind | mode | default route | graph |
|---|---|---|---|
| review | read | codex → claude (opus) | no |
| architect | read | claude (opus) → codex | yes |
| code | write | codex → claude (sonnet) | no |
| debug | write | claude (sonnet) → codex | no |

`openroute kinds` prints the effective table. A later backend is tried **only**
when the earlier one is not on PATH or looks out of quota / logged out (its
`limit_patterns` matched). A run that simply fails, times out or forgets its
`STATUS:` line is not retried elsewhere. For write kinds, if the failed attempt
already changed the working tree (git status/diff fingerprint), fallback stops
so two agents never stack edits; check `git status` and rerun with `--backend`.

### Limits

| limit | default | key |
|---|---|---|
| brief size (refused above) | 10000 bytes | `limits.max_brief_bytes` |
| brief size (warning) | 6000 bytes | `limits.warn_brief_bytes` |
| project knowledge in prompt | 2500 bytes | `limits.knowledge_bytes` |
| `remember` notes included | 15 most recent | `limits.memory_notes` |
| wall clock per attempt | 900 s | `limits.ttl_seconds` |
| graph query budget | 800 | `graph.budget` |

On timeout the whole process tree is killed (`taskkill /T` on Windows,
process group on POSIX). A run started from inside a routed run is refused
(`OPENROUTING_DEPTH`), so agents can't recurse into each other.

Projects can set `prompt.context` to `"large"` in `config.json` to allow whole-file reads when needed; the default is `"small"`. For example: `{"prompt": {"context": "large"}}`.

### Exit codes

| code | meaning |
|---|---|
| 0 | the backend reported `STATUS:` (DONE, BLOCKED or BUDGET_EXHAUSTED — read it) |
| 2 | usage error, bad brief, bad config, or nested run |
| 3 | backend ended without a `STATUS:` line |
| 4 | no backend in the route was available |
| 124 | TTL reached |
| 130 | interrupted |
| other | the backend's own non-zero exit code |

## Configuration

Layers, later wins: built-in defaults (`openroute config --defaults`) <
`~/.openrouting/config.json` < the project's `config.json`. Objects merge key
by key; lists (routes, commands) replace. Keys starting with `$` are comments.
`OPENROUTING_HOME` moves the home folder. `openroute config` prints the merged
result for the current project.

Routes can be changed from the command line (or the UI) instead of by hand. A
step is `BACKEND` or `BACKEND:MODEL`; `--project` writes the project's config,
whose route then replaces the global one for that kind:

```sh
openroute route show                      # each kind's route and where it is set
openroute route set code codex claude:sonnet
openroute route add review claude-2:opus --at 2
openroute route move review codex 1
openroute route remove review claude-2
openroute route reset review --project    # back to the global route
```

Every change is checked before it is written: if the result would not load
(an unknown backend, an empty route), nothing is saved. The old file is kept
as `config.json.bak-<time>` (the newest five), and the new file is written with
two-space indents, keeping key order and `$` comments.

Example: Claude Max for design and debugging, ChatGPT/Codex for the bulk of
coding and reviews, opencode as last resort:

```json
{
  "limits": { "ttl_seconds": 1200 },
  "kinds": {
    "review":    { "route": [{"backend": "codex"}, {"backend": "claude", "model": "opus"}] },
    "architect": { "route": [{"backend": "claude", "model": "opus"}, {"backend": "codex", "model": "gpt-5"}] },
    "code":      { "route": [{"backend": "codex"}, {"backend": "claude", "model": "sonnet"}, {"backend": "opencode"}] },
    "debug":     { "route": [{"backend": "claude", "model": "sonnet"}, {"backend": "codex"}] },
    "docs": {
      "description": "Write or update documentation",
      "mode": "write",
      "route": [{"backend": "claude", "model": "haiku"}],
      "graph": false
    }
  }
}
```

New kinds are just new keys. A new backend is a command template:

```json
"backends": {
  "gemini": {
    "command": ["gemini", "{model_args}", "{mode_args}", "-p", "{prompt}"],
    "model_args": ["-m", "{model}"],
    "modes": { "read": [], "write": ["--yolo"] },
    "prompt_via": "arg",
    "output": "text",
    "limit_patterns": ["quota", "rate limit"]
  }
}
```

Placeholders: `{model_args}` (dropped when no model is set), `{mode_args}`,
`{prompt}` (with `prompt_via: "arg"`), `{cwd}`. `output` is `text` (streamed
live; tokens via `usage_regex`) or `claude-json` (Claude Code's
`--output-format json`; tokens and cost read from it). `env` adds environment
variables for that backend.

A route step can also set `agent` and `env`. `agent` works with backends that
define `agent_args` (built in: opencode, as `--agent NAME`) and replaces the
mode args, so give read kinds a read-only agent. `env` is merged over the
backend's `env`. One opencode backend can then serve several kinds:

```json
"kinds": {
  "review": { "route": [{"backend": "opencode", "model": "provider/large", "agent": "review"}] },
  "code":   { "route": [{"backend": "opencode", "model": "provider/fast", "agent": "build",
                         "env": {"OPENCODE_DISABLE_CLAUDE_CODE_PROMPT": "1"}}] }
}
```

### Several accounts or subscriptions

The quick way, for Claude Code and Codex:

```sh
openroute account add claude claude-2 --kinds review,architect --model opus
openroute account login claude-2    # runs `claude auth login` with CLAUDE_CONFIG_DIR=~/.claude-2
openroute account test claude-2     # a tiny read-only brief; exit 0 when it answers
openroute account list              # every backend, its login folder and sign-in status
```

`account add` writes the backend and route steps described below. In a
terminal it asks whether to save the account in the global config (every
project) or in this project's config only; `--global` or `--project` answer
up front, and without a terminal it goes to the global config. An account
saved for one project is only known there, so run its `login` and `test`
from that project's folder (or with `-C`). It also creates the login folder
(`--dir`, default `~/.NAME`) and, for Codex, sets it to keep the login in a
file. `account remove NAME` takes the backend and its route steps out again;
the login folder is left alone.

Under the hood, each account is its own backend with `"extends"`. The backend starts from a
copy of the one it names and merges its own keys over it (dicts merge, lists
replace), so an account usually sets only `env`, pointing the CLI at that
account's login. A leading `~` in an `env` value means your home folder.

List the accounts in order in a route. When one hits its usage limit, the run
falls back to the next. Each account is a separate backend, so `openroute stats`
counts them separately, `doctor` lists them, and `--backend NAME` picks one.
Add as many as you have. To use them for one project only, put them in that
project's `config.json` (`openroute project` shows where it is).

| CLI | Where it keeps the login | Several accounts |
|---|---|---|
| Claude Code | the folder in `CLAUDE_CONFIG_DIR` (default `~/.claude`) | Yes, one folder per account |
| Codex | the folder in `CODEX_HOME` (default `~/.codex`) | Yes, one folder per account, with file credential storage |
| Antigravity (`agy`) | the OS keyring | Subscriptions: one at a time. Gemini API keys: several |

#### Claude Code

Sign each extra account in once, in its own folder:

```sh
CLAUDE_CONFIG_DIR=~/.claude-2 claude auth login
```

In PowerShell: `$env:CLAUDE_CONFIG_DIR = "$HOME\.claude-2"; claude auth login`.

```json
{
  "backends": {
    "claude-2": { "extends": "claude", "env": { "CLAUDE_CONFIG_DIR": "~/.claude-2" } }
  },
  "kinds": {
    "code": { "route": [{"backend": "claude", "model": "sonnet"}, {"backend": "claude-2", "model": "sonnet"}] }
  }
}
```

A second `CLAUDE_CONFIG_DIR` also has its own settings, `CLAUDE.md` and
plugins. openroute only needs the login.

#### Codex

Codex keeps its config and login in `CODEX_HOME`. Its
`cli_auth_credentials_store` setting can instead put the login in the OS
keyring, which every folder shares, so set each extra account's folder to
`file` before signing in (`openroute account add codex ...` does this for you):

```sh
mkdir -p ~/.codex-2
echo 'cli_auth_credentials_store = "file"' >> ~/.codex-2/config.toml
CODEX_HOME=~/.codex-2 codex login
```

In PowerShell, create `$HOME\.codex-2\config.toml` with the same line, then
run `$env:CODEX_HOME = "$HOME\.codex-2"; codex login`. The new folder starts
empty: copy over any other settings from `~/.codex/config.toml` that you need.

```json
{
  "backends": {
    "codex-2": { "extends": "codex", "env": { "CODEX_HOME": "~/.codex-2" } }
  },
  "kinds": {
    "code": { "route": [{"backend": "codex"}, {"backend": "codex-2"}] }
  }
}
```

#### Antigravity

openroute has no built-in Antigravity backend, so add one. It uses the CLI's
headless mode (`agy -p`). Like the Codex entry, it hasn't been run here, so
try a small read-only run first. Google's docs don't promise that `plan` mode
never edits files.

```json
{
  "backends": {
    "antigravity": {
      "description": "Antigravity CLI (agy)",
      "command": ["agy", "{model_args}", "{mode_args}", "-p", "{prompt}"],
      "model_args": ["--model", "{model}"],
      "modes": { "read": ["--mode", "plan"], "write": ["--mode", "auto"] },
      "prompt_via": "arg",
      "output": "text",
      "limit_patterns": ["authentication required", "quota", "rate limit", "resource_exhausted"]
    }
  }
}
```

`agy` keeps its subscription login in the OS keyring and has no setting or
environment variable to use a different one. So openroute can use only one
Antigravity subscription at a time: signing in to another account replaces the
login for every run on the machine.

Several Gemini API keys do work. With `"modelProvider": "gemini"` in
`~/.gemini/antigravity-cli/settings.json`, `agy` reads `GEMINI_API_KEY` from
its environment, so each backend can carry its own key. Add the first key to
the `antigravity` backend above, and one backend for each extra key:

```json
{
  "backends": {
    "antigravity":   { "env": { "GEMINI_API_KEY": "<first key>" } },
    "antigravity-2": { "extends": "antigravity", "env": { "GEMINI_API_KEY": "<second key>" } }
  }
}
```

That setting switches every `agy` run on the machine from the subscription to
API keys, which are billed per use. The keys are stored in plain text in
openroute's `config.json`, so keep that file private.

> **Codex flags are unverified.** The default `codex` entry
> (`codex exec --skip-git-repo-check --sandbox read-only|workspace-write -m MODEL -`)
> follows the Codex CLI docs but was not run here (codex wasn't installed).
> Try a small read-only run first (`openroute run review brief.txt --backend codex`)
> and override `backends.codex.command` / `modes` if your version differs.

## Project knowledge

Each project gets its own folder under `~/.openrouting/projects/<id>/`:

| file | purpose |
|---|---|
| `knowledge.md` | curated facts: stack, commands, conventions, pitfalls (edit by hand) |
| `memory.md` | dated notes appended by `openroute remember` |
| `config.json` | per-project overrides (routes, limits) |
| `runs.jsonl` | ledger of every run |
| `project.json` | id, root, remote |

The id is the normalized git remote (`github.com/me/app` → `github-com-me-app`),
so clones and worktrees share knowledge; without a remote it is the folder name
plus a hash of its path. Force one with `OPENROUTING_PROJECT=name`.

Before each run the non-empty sections of `knowledge.md` plus the latest
notes are put ahead of the brief, trimmed to `limits.knowledge_bytes`.
Template comments and empty headings are dropped, so an untouched template
adds nothing.

```powershell
openroute remember "integration tests need docker running"
openroute knowledge         # what the next prompt will include
openroute project           # id, root, paths
openroute project path      # the project's folder
openroute project list
```

## Graphify

For kinds with `"graph": true` (default: architect), when
[graphify](https://pypi.org/project/graphifyy/) is installed and the project is
a git repo, `openroute` builds `graphify-out/` locally (`GRAPHIFY_BACKEND=none`,
no model calls), keeps it out of git via `.git/info/exclude`, refreshes it on
later runs, and appends the query result for the brief's `Task:` line under
`## Code graph (partial; verify in the files)`. A graph the repo commits is
queried but never rewritten. Any failure just skips the section. Disable with
`"graph": {"enabled": false}` or `--no-graph`.

## Stats and agent instructions

```powershell
openroute stats         # runs, DONE rate, minutes, tokens by backend and kind (this project)
openroute stats --all   # every project
openroute instructions  # text to paste into CLAUDE.md / AGENTS.md telling an agent how to delegate
```

## Tests

```powershell
go test ./...                               # needs Python for the fake backend
python -m unittest discover -s tests -t .   # frozen Python version
```

The tests use a fake backend script, so no real CLI or quota is needed.
