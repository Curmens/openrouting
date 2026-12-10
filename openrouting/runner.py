"""Run a brief on the backends in a kind's route, falling back when one is unavailable."""
from __future__ import annotations

import codecs
import datetime as _dt
import hashlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import threading
import time
from dataclasses import dataclass, field
from pathlib import Path

from . import brief as brief_mod

DEPTH_ENV = "OPENROUTING_DEPTH"

# Exit codes
EXIT_USAGE = 2
EXIT_NO_STATUS = 3
EXIT_ALL_UNAVAILABLE = 4
EXIT_TIMEOUT = 124


@dataclass
class Attempt:
    backend: str
    model: str | None
    outcome: str  # done | no_status | timeout | unavailable | missing | failed
    rc: int | None = None
    status: str | None = None
    seconds: float = 0.0
    tokens: dict = field(default_factory=dict)
    reason: str = ""
    text: str = ""


def build_command(backend: dict, model: str | None, mode: str, prompt: str, cwd: Path,
                  agent: str | None = None) -> tuple[list[str], str | None]:
    argv: list[str] = []
    for part in backend["command"]:
        if part == "{model_args}":
            if model:
                argv += [a.replace("{model}", model) for a in backend.get("model_args", [])]
        elif part == "{mode_args}":
            if agent and backend.get("agent_args"):
                # The named agent carries its own permissions, so it replaces the mode's args.
                argv += [a.replace("{agent}", agent) for a in backend["agent_args"]]
            else:
                argv += list(backend.get("modes", {}).get(mode, []))
        elif part == "{prompt}":
            argv.append(prompt)
        else:
            argv.append(part.replace("{cwd}", str(cwd)))
    stdin = prompt if backend.get("prompt_via", "stdin") == "stdin" else None
    return argv, stdin


def current_depth() -> int:
    """Nesting depth from OPENROUTING_DEPTH; an unreadable value counts as nested."""
    raw = os.environ.get(DEPTH_ENV, "").strip()
    if not raw:
        return 0
    try:
        return max(int(raw), 0)
    except ValueError:
        return 1


def exit_code_of(rc: int | None) -> int:
    """Map a child's return code to a usable exit code (signal deaths become 128+N)."""
    if rc is None:
        return 1
    if rc < 0:
        return 128 + (-rc)
    return rc


def _wait(proc: subprocess.Popen, seconds: float) -> bool:
    try:
        proc.wait(timeout=seconds)
        return True
    except subprocess.TimeoutExpired:
        return False


class _WinJob:
    """A Windows Job Object that kills every process in it when closed or terminated.

    Unlike taskkill /T, it still reaches grandchildren after the backend itself
    has exited, and the OS kills the job's processes if openroute dies outright.
    """

    def __init__(self) -> None:
        import ctypes
        from ctypes import wintypes

        class IO_COUNTERS(ctypes.Structure):
            _fields_ = [(n, ctypes.c_ulonglong) for n in (
                "ReadOperationCount", "WriteOperationCount", "OtherOperationCount",
                "ReadTransferCount", "WriteTransferCount", "OtherTransferCount")]

        class BASIC(ctypes.Structure):
            _fields_ = [
                ("PerProcessUserTimeLimit", ctypes.c_longlong),
                ("PerJobUserTimeLimit", ctypes.c_longlong),
                ("LimitFlags", wintypes.DWORD),
                ("MinimumWorkingSetSize", ctypes.c_size_t),
                ("MaximumWorkingSetSize", ctypes.c_size_t),
                ("ActiveProcessLimit", wintypes.DWORD),
                ("Affinity", ctypes.c_size_t),
                ("PriorityClass", wintypes.DWORD),
                ("SchedulingClass", wintypes.DWORD),
            ]

        class EXTENDED(ctypes.Structure):
            _fields_ = [
                ("BasicLimitInformation", BASIC),
                ("IoInfo", IO_COUNTERS),
                ("ProcessMemoryLimit", ctypes.c_size_t),
                ("JobMemoryLimit", ctypes.c_size_t),
                ("PeakProcessMemoryUsed", ctypes.c_size_t),
                ("PeakJobMemoryUsed", ctypes.c_size_t),
            ]

        k32 = ctypes.WinDLL("kernel32", use_last_error=True)
        k32.CreateJobObjectW.restype = wintypes.HANDLE
        k32.CreateJobObjectW.argtypes = [ctypes.c_void_p, wintypes.LPCWSTR]
        k32.SetInformationJobObject.argtypes = [wintypes.HANDLE, ctypes.c_int, ctypes.c_void_p, wintypes.DWORD]
        k32.AssignProcessToJobObject.argtypes = [wintypes.HANDLE, wintypes.HANDLE]
        k32.TerminateJobObject.argtypes = [wintypes.HANDLE, wintypes.UINT]
        k32.CloseHandle.argtypes = [wintypes.HANDLE]
        self._k32 = k32
        self.handle = k32.CreateJobObjectW(None, None)
        if not self.handle:
            raise OSError(ctypes.get_last_error(), "CreateJobObject failed")
        info = EXTENDED()
        info.BasicLimitInformation.LimitFlags = 0x2000  # JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
        if not k32.SetInformationJobObject(self.handle, 9, ctypes.byref(info), ctypes.sizeof(info)):
            self.close()
            raise OSError(ctypes.get_last_error(), "SetInformationJobObject failed")

    def assign(self, proc: subprocess.Popen) -> bool:
        return bool(self._k32.AssignProcessToJobObject(self.handle, int(proc._handle)))  # type: ignore[attr-defined]

    def terminate(self) -> None:
        if self.handle:
            self._k32.TerminateJobObject(self.handle, 1)

    def close(self) -> None:
        if self.handle:
            self._k32.CloseHandle(self.handle)
            self.handle = None


def _resume(proc: subprocess.Popen) -> None:
    """Resume a process started with CREATE_SUSPENDED."""
    import ctypes
    ntdll = ctypes.WinDLL("ntdll")
    ntdll.NtResumeProcess.argtypes = [ctypes.c_void_p]
    ntdll.NtResumeProcess(int(proc._handle))  # type: ignore[attr-defined]


def _kill_tree(proc: subprocess.Popen) -> None:
    """Kill the backend and everything it started; never blocks for long."""
    if os.name == "nt":
        job = getattr(proc, "_openroute_job", None)
        if job is not None:
            # Reaches leftovers even after the backend itself has exited.
            job.terminate()
            if _wait(proc, 10):
                return
        if proc.poll() is not None:
            return
        try:
            r = subprocess.run(["taskkill", "/PID", str(proc.pid), "/T", "/F"], capture_output=True, timeout=15)
            killed = r.returncode == 0
        except (OSError, subprocess.SubprocessError):
            killed = False
        if not (killed and _wait(proc, 10)):
            try:
                proc.kill()
            except OSError:
                pass
            _wait(proc, 10)
        return
    # POSIX: the child leads its own process group (start_new_session), so the
    # group outlives it and also catches grandchildren left behind after it exits.
    try:
        os.killpg(proc.pid, signal.SIGTERM)
    except (ProcessLookupError, PermissionError):
        return
    if proc.poll() is None:
        _wait(proc, 5)
    try:
        os.killpg(proc.pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        pass
    _wait(proc, 5)


# Signals that end openroute; while a backend runs they kill its tree first.
_STOP_SIGNALS = [getattr(signal, n) for n in ("SIGTERM", "SIGHUP", "SIGBREAK") if hasattr(signal, n)]


def _raise_exit(signum, _frame) -> None:
    raise SystemExit(128 + signum)


def execute(argv: list[str], stdin: str | None, cwd: Path, ttl: int, env: dict, echo_stdout: bool) -> tuple[int, str, str, bool]:
    """Run argv; echo stderr (and stdout if asked) live; return (rc, stdout, stderr, timed_out).

    The TTL covers the whole run, including handing over the prompt. On Ctrl+C,
    SIGTERM or SIGHUP the process tree is killed before openroute exits.
    """
    previous: dict = {}
    if threading.current_thread() is threading.main_thread():
        for sig in _STOP_SIGNALS:
            try:
                previous[sig] = signal.signal(sig, _raise_exit)
            except (OSError, ValueError):
                pass
    try:
        return _execute(argv, stdin, cwd, ttl, env, echo_stdout)
    finally:
        for sig, handler in previous.items():
            try:
                signal.signal(sig, handler)
            except (OSError, ValueError, TypeError):
                pass


def _execute(argv: list[str], stdin: str | None, cwd: Path, ttl: int, env: dict, echo_stdout: bool) -> tuple[int, str, str, bool]:
    kwargs: dict = {}
    job: _WinJob | None = None
    if os.name == "nt":
        kwargs["creationflags"] = subprocess.CREATE_NEW_PROCESS_GROUP  # type: ignore[attr-defined]
        try:
            job = _WinJob()
            # Start suspended so nothing escapes before the process is in the job.
            kwargs["creationflags"] |= 0x4  # CREATE_SUSPENDED
        except OSError:
            job = None
    else:
        kwargs["start_new_session"] = True
    try:
        proc = subprocess.Popen(
            argv, cwd=cwd, env=env,
            stdin=subprocess.PIPE if stdin is not None else subprocess.DEVNULL,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            **kwargs,
        )
    except BaseException:
        if job is not None:
            job.close()
        raise
    try:
        if job is not None:
            if job.assign(proc):
                proc._openroute_job = job  # type: ignore[attr-defined]
            else:
                job.close()
                job = None
            _resume(proc)
        return _supervise(proc, stdin, ttl, echo_stdout)
    except BaseException:
        # Ctrl+C, a stop signal or any error, however early: don't leave it running.
        _kill_tree(proc)
        raise
    finally:
        if job is not None:
            job.close()  # kills anything still in the job


def _supervise(proc: subprocess.Popen, stdin: str | None, ttl: int, echo_stdout: bool) -> tuple[int, str, str, bool]:
    out_chunks: list[str] = []
    err_chunks: list[str] = []

    def pump(stream, sink: list[str], echo) -> None:
        # Read whatever is available rather than whole lines, so a final line
        # without a newline is kept even if a leftover process holds the pipe.
        decoder = codecs.getincrementaldecoder("utf-8")("replace")
        fd = stream.fileno()
        try:
            while True:
                raw = os.read(fd, 65536)
                text = decoder.decode(raw, final=not raw)
                if text:
                    sink.append(text)
                    if echo is not None:
                        try:
                            echo.write(text)
                            echo.flush()
                        except (OSError, ValueError):
                            echo = None  # our own output went away; keep capturing
                if not raw:
                    break
        except (OSError, ValueError):
            pass
        finally:
            try:
                stream.close()
            except OSError:
                pass

    def feed() -> None:
        try:
            proc.stdin.write(stdin.encode("utf-8"))
            proc.stdin.close()
        except (OSError, ValueError):
            pass

    threads = [
        threading.Thread(target=pump, args=(proc.stdout, out_chunks, sys.stdout if echo_stdout else None), daemon=True),
        threading.Thread(target=pump, args=(proc.stderr, err_chunks, sys.stderr), daemon=True),
    ]
    if stdin is not None:
        threads.append(threading.Thread(target=feed, daemon=True))
    for t in threads:
        t.start()
    timed_out = False
    deadline = time.monotonic() + ttl
    # Short waits keep Ctrl+C responsive on Windows, where a long wait can't be interrupted.
    while proc.poll() is None:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            timed_out = True
            _kill_tree(proc)
            break
        _wait(proc, min(0.5, remaining))
    else:
        _kill_tree(proc)  # leftovers that outlived the backend
    for t in threads[:2]:
        t.join(timeout=2)
    rc = proc.returncode if proc.returncode is not None else -1
    return rc, "".join(out_chunks), "".join(err_chunks), timed_out


def parse_output(backend: dict, stdout: str, stderr: str) -> tuple[str, dict, bool]:
    """Return (result_text, tokens, backend_says_error)."""
    tokens: dict = {}
    if backend.get("output") == "claude-json":
        data = None
        for line in reversed(stdout.strip().splitlines()):
            line = line.strip()
            if line.startswith("{"):
                try:
                    data = json.loads(line)
                    break
                except json.JSONDecodeError:
                    continue
        if data is None:
            try:
                data = json.loads(stdout)
            except json.JSONDecodeError:
                return stdout, tokens, False
        if not isinstance(data, dict):
            return stdout, tokens, False
        usage = data.get("usage") or {}
        for key, name in (("input_tokens", "input"), ("cache_creation_input_tokens", "cache_write"),
                          ("cache_read_input_tokens", "cache_read"), ("output_tokens", "output")):
            if isinstance(usage.get(key), int):
                tokens[name] = usage[key]
        if isinstance(data.get("total_cost_usd"), (int, float)):
            tokens["cost_usd"] = round(data["total_cost_usd"], 4)
        return str(data.get("result") or ""), tokens, bool(data.get("is_error"))
    regex = backend.get("usage_regex")
    if regex:
        found = re.findall(regex, stdout + "\n" + stderr, flags=re.I)
        if found:
            tokens["total"] = int(found[-1].replace(",", ""))
    return stdout, tokens, False


def _limit_hit(backend: dict, *texts: str) -> str | None:
    blob = "\n".join(texts).lower()
    for pat in backend.get("limit_patterns", []):
        if pat.lower() in blob:
            return pat
    return None


def worktree_fingerprint(cwd: Path) -> str | None:
    """Hash of git status, tracked diffs and untracked file contents.

    Used to tell whether a failed write run changed anything. Untracked files
    are hashed by content because neither status nor diff shows edits to them.
    """
    try:
        st = subprocess.run(["git", "status", "--porcelain", "-z", "--untracked-files=all"],
                            cwd=cwd, capture_output=True, timeout=30)
        df = subprocess.run(["git", "diff"], cwd=cwd, capture_output=True, timeout=60)
        dc = subprocess.run(["git", "diff", "--cached"], cwd=cwd, capture_output=True, timeout=60)
    except (OSError, subprocess.TimeoutExpired):
        return None
    if st.returncode != 0 or df.returncode != 0 or dc.returncode != 0:
        return None
    h = hashlib.sha1()
    for part in (st.stdout, df.stdout, dc.stdout):
        h.update(part)
        h.update(b"\0")
    entries = st.stdout.split(b"\0")
    for entry in entries:
        if not entry.startswith(b"?? "):
            continue
        rel = entry[3:]
        h.update(rel + b"\0")
        path = Path(cwd) / os.fsdecode(rel)
        try:
            with open(path, "rb") as fh:
                for chunk in iter(lambda: fh.read(1 << 20), b""):
                    h.update(chunk)
        except OSError:
            h.update(b"<unreadable>")
    return h.hexdigest()


def expand_home(value: str) -> str:
    """A leading ~ in an env value means the home folder (e.g. CLAUDE_CONFIG_DIR=~/.claude-work)."""
    if value == "~" or value.startswith(("~/", "~\\")):
        return str(Path.home()) + value[1:]
    return value


def step_detail(step: dict) -> str:
    """'MODEL, agent NAME' for a route step; either part may be missing."""
    parts = [step.get("model") or "", f"agent {step['agent']}" if step.get("agent") else ""]
    return ", ".join(p for p in parts if p)


def step_backend(cfg: dict, step: dict) -> dict:
    """The step's backend, with the step's env (if any) merged over the backend's env."""
    backend = cfg["backends"][step["backend"]]
    if step.get("env"):
        backend = {**backend, "env": {**backend.get("env", {}), **step["env"]}}
    return backend


def run_backend(name: str, backend: dict, model: str | None, mode: str, prompt: str,
                cwd: Path, ttl: int, agent: str | None = None) -> Attempt:
    argv, stdin = build_command(backend, model, mode, prompt, cwd, agent)
    exe = shutil.which(argv[0])
    if not exe:
        return Attempt(name, model, "missing", reason=f"'{argv[0]}' not found on PATH")
    argv[0] = exe
    if os.name == "nt" and exe.lower().endswith((".cmd", ".bat")) and stdin is None and prompt in argv:
        # cmd.exe would cut the prompt at its first newline and expand & | % ^.
        return Attempt(name, model, "unavailable",
                       reason=f"'{exe}' is a batch launcher, which cannot receive the prompt as an argument; "
                              f"point backends.{name}.command at the real executable or use prompt_via \"stdin\"")
    env = dict(os.environ)
    env[DEPTH_ENV] = str(current_depth() + 1)
    env.update({k: expand_home(str(v)) for k, v in backend.get("env", {}).items()})
    echo = backend.get("output", "text") == "text"
    start = time.monotonic()
    try:
        rc, out, err, timed_out = execute(argv, stdin, cwd, ttl, env, echo_stdout=echo)
    except FileNotFoundError as exc:
        return Attempt(name, model, "missing", reason=str(exc))
    except OSError as exc:  # e.g. WinError 206: command line too long; nothing ran
        return Attempt(name, model, "unavailable", reason=f"could not start: {exc}")
    secs = round(time.monotonic() - start, 1)
    text, tokens, is_error = parse_output(backend, out, err)
    status = brief_mod.status_of(text)
    a = Attempt(name, model, "failed", rc=rc, status=status, seconds=secs, tokens=tokens, text=text)
    if timed_out:
        a.outcome, a.reason = "timeout", f"TTL of {ttl}s reached"
    elif status:
        a.outcome = "done"
    else:
        hit = _limit_hit(backend, text, out, err)
        # A clean exit only counts as a limit when the reply is little more than the message.
        if hit and (rc != 0 or is_error or len(text.strip()) < 300):
            a.outcome, a.reason = "unavailable", f"looks like a usage/auth limit ('{hit}')"
        else:
            a.outcome = "no_status"
            a.reason = f"ended without a STATUS: report (exit code {rc})"
    return a


def run(cfg: dict, kind_name: str, prompt: str, cwd: Path, route: list[dict], ttl: int,
        log=lambda msg: print(msg, file=sys.stderr)) -> tuple[int, list[Attempt]]:
    kind = cfg["kinds"][kind_name]
    mode = kind["mode"]
    attempts: list[Attempt] = []
    before = worktree_fingerprint(cwd) if mode == "write" else None
    for i, step in enumerate(route):
        name = step["backend"]
        backend = step_backend(cfg, step)
        model = step.get("model")
        detail = step_detail(step)
        label = f"{name}" + (f" ({detail})" if detail else "")
        log(f"openroute: {kind_name} -> {label} [{mode}]")
        a = run_backend(name, backend, model, mode, prompt, cwd, ttl, step.get("agent"))
        attempts.append(a)
        if a.outcome not in ("missing", "unavailable"):
            break
        log(f"openroute: {label} unavailable: {a.reason}")
        if i + 1 < len(route):
            after = worktree_fingerprint(cwd) if mode == "write" and before is not None else None
            if mode == "write" and before is not None and after != before:
                what = ("the working tree changed during the failed run" if after is not None
                        else "could not check the working tree (git failed)")
                log(f"openroute: {what}; not falling back "
                    "(check `git status`, then rerun with --backend to choose)")
                break
            log("openroute: falling back to the next backend")
    last = attempts[-1]
    if last.outcome == "done":
        code = exit_code_of(last.rc)
    elif last.outcome == "timeout":
        code = EXIT_TIMEOUT
    elif last.outcome in ("missing", "unavailable"):
        code = EXIT_ALL_UNAVAILABLE
    elif last.outcome == "no_status":
        code = EXIT_NO_STATUS if (last.rc or 0) == 0 else exit_code_of(last.rc)
    else:
        code = exit_code_of(last.rc) or 1
    return code, attempts


def ledger_entry(kind: str, attempts: list[Attempt], brief_bytes: int, prompt_bytes: int, code: int) -> dict:
    last = attempts[-1]
    return {
        "time": _dt.datetime.now().isoformat(timespec="seconds"),
        "kind": kind,
        "backend": last.backend,
        "model": last.model,
        "outcome": last.outcome,
        "status": last.status,
        "exit": code,
        "seconds": last.seconds,
        "brief_bytes": brief_bytes,
        "prompt_bytes": prompt_bytes,
        "tokens": last.tokens,
        "fallbacks": [f"{a.backend}:{a.outcome}" for a in attempts[:-1]],
    }
