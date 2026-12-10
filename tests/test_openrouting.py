import io
import json
import os
import signal
import sys
import tempfile
import time
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

from openrouting import brief, cli, config, projects, runner

FAKE = str(Path(__file__).with_name("fake_backend.py"))
GOOD_BRIEF = "Task: add a flag\nDone when: tests pass\nBudget: 3 attempts\nEvidence required: test output\n"


def fake_backend(mode: str, output: str = "text") -> dict:
    return {
        "command": [sys.executable, FAKE, mode, "{model_args}", "{mode_args}"],
        "model_args": ["--model", "{model}"],
        "modes": {"read": ["ro"], "write": ["rw"]},
        "prompt_via": "stdin",
        "output": output,
        "usage_regex": "tokens used:?\\s*([0-9][0-9,]*)",
        "limit_patterns": ["usage limit"],
    }


class Base(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.home = Path(self.tmp.name) / "home"
        self.work = Path(self.tmp.name) / "work"
        self.work.mkdir(parents=True)
        self.env = mock.patch.dict(os.environ, {"OPENROUTING_HOME": str(self.home)})
        self.env.start()
        os.environ.pop("OPENROUTING_PROJECT", None)
        os.environ.pop(runner.DEPTH_ENV, None)

    def tearDown(self):
        self.env.stop()
        self.tmp.cleanup()

    def write_global(self, data: dict):
        self.home.mkdir(parents=True, exist_ok=True)
        config.global_config_path().write_text(json.dumps(data), encoding="utf-8")

    def cli(self, *argv, stdin: str | None = None):
        out, err = io.StringIO(), io.StringIO()
        fake_stdin = io.TextIOWrapper(io.BytesIO((stdin or "").encode()), encoding="utf-8")
        fake_stdin.isatty = lambda: stdin is None  # type: ignore[method-assign]
        with mock.patch.object(sys, "stdin", fake_stdin), redirect_stdout(out), redirect_stderr(err):
            code = cli.main(["-C", str(self.work), *argv])
        return code, out.getvalue(), err.getvalue()


class BriefTests(unittest.TestCase):
    def test_missing_fields(self):
        with self.assertRaises(brief.BriefError) as ctx:
            brief.check("Task: x\n", 10000, 6000)
        self.assertIn("Done when:", str(ctx.exception))

    def test_size_limits(self):
        big = GOOD_BRIEF + "Context: " + "x" * 7000
        self.assertTrue(brief.check(big, 10000, 6000))
        with self.assertRaises(brief.BriefError):
            brief.check(GOOD_BRIEF + "x" * 11000, 10000, 6000)

    def test_read_mode_rule_and_order(self):
        p = brief.assemble(GOOD_BRIEF, "read", "## Project knowledge: a\nK", "## Code graph\nG")
        self.assertIn("read-only run", p)
        self.assertLess(p.index("Project knowledge"), p.index("## Brief"))
        self.assertLess(p.index("## Brief"), p.index("## Code graph"))
        self.assertNotIn("read-only run", brief.assemble(GOOD_BRIEF, "write"))

    def test_no_attribution_rule(self):
        for mode in ("read", "write"):
            self.assertIn("No attribution", brief.assemble(GOOD_BRIEF, mode))

    def test_status(self):
        self.assertEqual(brief.status_of("x\n**STATUS:** done"), "DONE")
        self.assertIsNone(brief.status_of("the status is fine"))


class ProjectTests(Base):
    def test_remote_normalization(self):
        for url in ("git@github.com:Me/App.git", "https://github.com/me/app", "ssh://git@github.com:22/me/app.git"):
            self.assertEqual(projects.normalize_remote(url), "github.com/me/app")

    def test_path_projects_are_separate(self):
        other = Path(self.tmp.name) / "other"
        other.mkdir()
        a, b = projects.resolve(self.work), projects.resolve(other)
        self.assertNotEqual(a.id, b.id)
        projects.remember(a, "uses tabs")
        self.assertIn("uses tabs", projects.knowledge_block(a, 2500, 15))
        self.assertEqual(projects.knowledge_block(b, 2500, 15), "")

    def test_forced_project(self):
        with mock.patch.dict(os.environ, {"OPENROUTING_PROJECT": "My Thing"}):
            self.assertEqual(projects.resolve(self.work).id, "my-thing")

    def test_template_is_empty_knowledge(self):
        p = projects.resolve(self.work)
        self.assertEqual(projects.knowledge_block(p, 2500, 15), "")
        p.knowledge_path.write_text("# T\n\n## Stack\nPython 3.12\n\n## Pitfalls\n", encoding="utf-8")
        block = projects.knowledge_block(p, 2500, 15)
        self.assertIn("## Stack\nPython 3.12", block)
        self.assertNotIn("Pitfalls", block)

    def test_knowledge_trimmed(self):
        p = projects.resolve(self.work)
        p.knowledge_path.write_text("## Stack\n" + "\n".join(f"line {i} " + "y" * 50 for i in range(200)),
                                    encoding="utf-8")
        block = projects.knowledge_block(p, 1000, 15)
        self.assertLessEqual(len(block.encode()), 1000)
        self.assertIn("trimmed", block)


class ConfigTests(Base):
    def test_merge_and_validate(self):
        self.write_global({"$comment": "x", "limits": {"ttl_seconds": 5}})
        cfg = config.load()
        self.assertEqual(cfg["limits"]["ttl_seconds"], 5)
        self.assertEqual(cfg["limits"]["max_brief_bytes"], 10000)
        self.write_global({"kinds": {"code": {"route": [{"backend": "nope"}]}}})
        with self.assertRaises(config.ConfigError):
            config.load()

    def test_project_override(self):
        p = projects.resolve(self.work)
        p.config_path.write_text(json.dumps({"limits": {"knowledge_bytes": 99}}), encoding="utf-8")
        self.assertEqual(config.load(p.config_path)["limits"]["knowledge_bytes"], 99)

    def test_build_command(self):
        b = config.DEFAULT_CONFIG["backends"]["codex"]
        argv, stdin = runner.build_command(b, None, "read", "P", self.work)
        self.assertEqual(argv, ["codex", "exec", "--skip-git-repo-check", "--sandbox", "read-only", "-"])
        self.assertEqual(stdin, "P")
        o = config.DEFAULT_CONFIG["backends"]["opencode"]
        argv, stdin = runner.build_command(o, "m1", "write", "P", self.work)
        self.assertEqual(argv[-1], "P")
        self.assertIn("m1", argv)
        self.assertIsNone(stdin)
        # A named agent replaces the mode's agent.
        argv, _ = runner.build_command(o, None, "read", "P", self.work, "review")
        self.assertEqual(argv[argv.index("--agent") + 1], "review")
        self.assertNotIn("plan", argv)

    def test_opencode_auth_error_is_a_limit(self):
        o = config.DEFAULT_CONFIG["backends"]["opencode"]
        self.assertEqual(runner._limit_hit(o, "Error: Incorrect API key provided."), "incorrect api key")

    def test_route_step_agent_and_env_are_validated(self):
        self.write_global({"kinds": {"review": {"route": [
            {"backend": "opencode", "agent": "review", "env": {"X": "1"}}]}}})
        config.load()
        code, out, err = self.cli("kinds")
        self.assertEqual(code, 0, err)
        self.assertIn("opencode(agent review)", out)
        for step in ({"backend": "codex", "agent": "review"},  # codex has no agent_args
                     {"backend": "opencode", "agent": ""},
                     {"backend": "opencode", "env": "X=1"}):
            self.write_global({"kinds": {"review": {"route": [step]}}})
            with self.assertRaises(config.ConfigError, msg=str(step)):
                config.load()

    def test_claude_subscription_limits_are_limits(self):
        c = config.DEFAULT_CONFIG["backends"]["claude"]
        for msg in ("You've hit your session limit · resets 4pm",
                    "You've hit your weekly limit · resets Dec 15",
                    "You're out of extra usage · resets 4pm"):
            self.assertIsNotNone(runner._limit_hit(c, msg), msg)

    def test_backend_extends(self):
        self.write_global({
            "backends": {"claude-work": {"extends": "claude", "env": {"CLAUDE_CONFIG_DIR": "~/.claude-work"}}},
            "kinds": {"review": {"route": [{"backend": "claude", "model": "opus"},
                                           {"backend": "claude-work", "model": "opus"}]}},
        })
        cfg = config.load()
        work, base = cfg["backends"]["claude-work"], cfg["backends"]["claude"]
        self.assertEqual(work["command"], base["command"])
        self.assertEqual(work["limit_patterns"], base["limit_patterns"])
        self.assertEqual(work["env"], {"CLAUDE_CONFIG_DIR": "~/.claude-work"})
        code, out, err = self.cli("kinds")
        self.assertEqual(code, 0, err)
        self.assertIn("claude(opus) -> claude-work(opus)", out)
        for backends, msg in (({"x": {"extends": "nope"}}, "backend 'x': extends unknown backend 'nope'"),
                              ({"x": {"extends": "y"}, "y": {"extends": "x"}}, "backend 'x': extends loop (x -> y -> x)"),
                              ({"x": {"extends": 5}}, "backend 'x': extends must be a backend name")):
            self.write_global({"backends": backends})
            with self.assertRaises(config.ConfigError) as cm:
                config.load()
            self.assertIn(msg, str(cm.exception))


class RunTests(Base):
    def setup_backends(self, **backends):
        kinds = {"code": {"mode": "write", "route": [{"backend": n} for n in backends], "graph": False}}
        self.write_global({"backends": backends, "kinds": kinds})

    def test_done(self):
        self.setup_backends(a=fake_backend("done"))
        code, out, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        self.assertIn("STATUS: DONE", out)
        runs = projects.resolve(self.work).runs_path.read_text().splitlines()
        entry = json.loads(runs[-1])
        self.assertEqual((entry["backend"], entry["status"], entry["tokens"]), ("a", "DONE", {"total": 1234}))

    def test_fallback_on_limit_and_missing(self):
        missing = fake_backend("done")
        missing["command"] = ["definitely-not-a-real-binary-xyz"]
        self.setup_backends(gone=missing, limited=fake_backend("limit"), b=fake_backend("done"))
        code, out, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        self.assertIn("falling back", err)
        entry = json.loads(projects.resolve(self.work).runs_path.read_text().splitlines()[-1])
        self.assertEqual(entry["fallbacks"], ["gone:missing", "limited:unavailable"])

    def test_claude_auth_failure_falls_back(self):
        auth = fake_backend("authfail", output="claude-json")
        auth["limit_patterns"] = config.DEFAULT_CONFIG["backends"]["claude"]["limit_patterns"]
        self.setup_backends(c=auth, b=fake_backend("done"))
        code, _, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        entry = json.loads(projects.resolve(self.work).runs_path.read_text().splitlines()[-1])
        self.assertEqual(entry["fallbacks"], ["c:unavailable"])

    def test_all_unavailable(self):
        self.setup_backends(limited=fake_backend("limit"))
        code, _, _ = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, runner.EXIT_ALL_UNAVAILABLE)

    def test_no_status_does_not_fall_back(self):
        self.setup_backends(a=fake_backend("nostatus"), b=fake_backend("done"))
        code, _, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, runner.EXIT_NO_STATUS)
        self.assertNotIn("falling back", err)

    def test_timeout(self):
        self.setup_backends(a=fake_backend("sleep"))
        code, _, _ = self.cli("run", "code", "--ttl", "2", stdin=GOOD_BRIEF)
        self.assertEqual(code, runner.EXIT_TIMEOUT)

    def test_ttl_covers_prompt_handover(self):
        self.setup_backends(a=fake_backend("noread"))
        big = GOOD_BRIEF + "Context: " + "x" * 9000 + chr(10)
        start = time.monotonic()
        code, _, _ = self.cli("run", "code", "--ttl", "2", stdin=big)
        self.assertEqual(code, runner.EXIT_TIMEOUT)
        self.assertLess(time.monotonic() - start, 20)

    def test_leftover_child_keeps_last_line(self):
        self.setup_backends(a=fake_backend("orphan"))
        start = time.monotonic()
        code, out, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        self.assertIn("STATUS: DONE", out)
        self.assertLess(time.monotonic() - start, 5.5)

    def test_non_object_json_is_no_status(self):
        self.setup_backends(a=fake_backend("jsonlist", output="claude-json"))
        code, _, _ = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, runner.EXIT_NO_STATUS)

    def test_limit_word_in_long_reply_does_not_fall_back(self):
        self.setup_backends(a=fake_backend("longmention"), b=fake_backend("done"))
        code, _, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, runner.EXIT_NO_STATUS)
        self.assertNotIn("falling back", err)

    def test_bad_depth_value_is_refused_not_crash(self):
        self.setup_backends(a=fake_backend("done"))
        with mock.patch.dict(os.environ, {runner.DEPTH_ENV: "abc"}):
            code, _, _ = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, runner.EXIT_USAGE)

    @unittest.skipUnless(os.name == "nt", "batch launchers are Windows-only")
    def test_batch_launcher_with_prompt_arg_falls_back(self):
        cmd = self.work / "agent.cmd"
        cmd.write_text("@echo STATUS: DONE" + chr(13) + chr(10), encoding="utf-8")
        launcher = {"command": [str(cmd), "{prompt}"], "prompt_via": "arg", "output": "text"}
        self.setup_backends(bat=launcher, b=fake_backend("done"))
        code, _, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        self.assertIn("batch launcher", err)

    def test_interrupt_kills_backend(self):
        real_wait = runner._wait
        calls = {"n": 0}

        def interrupt_once(proc, seconds):
            calls["n"] += 1
            if calls["n"] == 2:
                raise KeyboardInterrupt
            return real_wait(proc, seconds)

        seen = []
        real_kill = runner._kill_tree
        with mock.patch.object(runner, "_wait", side_effect=interrupt_once),                 mock.patch.object(runner, "_kill_tree", side_effect=lambda p: (seen.append(p), real_kill(p))):
            with self.assertRaises(KeyboardInterrupt):
                runner.execute([sys.executable, FAKE, "sleep"], None, self.work, 60, dict(os.environ), False)
        self.assertTrue(seen)
        self.assertIsNotNone(seen[0].poll())

    def test_exit_code_mapping(self):
        self.assertEqual(runner.exit_code_of(-9), 137)
        self.assertEqual(runner.exit_code_of(5), 5)
        self.assertEqual(runner.exit_code_of(None), 1)

    def test_leftover_grandchild_is_killed_after_normal_exit(self):
        marker = self.work / "survived.txt"
        env = dict(os.environ, FAKE_MARKER=str(marker))
        rc, out, _, timed_out = runner.execute([sys.executable, FAKE, "leftover"], None, self.work, 30, env, False)
        self.assertEqual(rc, 0)
        self.assertIn("STATUS: DONE", out)
        time.sleep(4.5)
        self.assertFalse(marker.exists(), "a process the backend started outlived the run")

    def test_stop_signal_kills_backend_and_exits(self):
        real_wait = runner._wait
        calls = {"n": 0}

        def signal_once(proc, seconds):
            calls["n"] += 1
            if calls["n"] == 2:
                signal.raise_signal(signal.SIGTERM)
            return real_wait(proc, seconds)

        seen = []
        real_kill = runner._kill_tree
        before = signal.getsignal(signal.SIGTERM)
        with mock.patch.object(runner, "_wait", side_effect=signal_once), \
                mock.patch.object(runner, "_kill_tree", side_effect=lambda p: (seen.append(p), real_kill(p))):
            with self.assertRaises(SystemExit) as ctx:
                runner.execute([sys.executable, FAKE, "sleep"], None, self.work, 60, dict(os.environ), False)
        self.assertEqual(ctx.exception.code, 128 + signal.SIGTERM)
        self.assertTrue(seen)
        self.assertIsNotNone(seen[0].poll())
        self.assertEqual(signal.getsignal(signal.SIGTERM), before)

    def test_interrupt_before_supervision_kills_backend(self):
        seen = []
        real_kill = runner._kill_tree
        with mock.patch.object(runner, "_supervise", side_effect=KeyboardInterrupt), \
                mock.patch.object(runner, "_kill_tree", side_effect=lambda p: (seen.append(p), real_kill(p))):
            with self.assertRaises(KeyboardInterrupt):
                runner.execute([sys.executable, FAKE, "sleep"], None, self.work, 60, dict(os.environ), False)
        self.assertTrue(seen)
        self.assertIsNotNone(seen[0].poll())

    def test_broken_echo_keeps_capturing(self):
        class Broken:
            def write(self, _text):
                raise BrokenPipeError

            def flush(self):
                raise BrokenPipeError

        with mock.patch.object(sys, "stdout", Broken()), mock.patch.object(sys, "stderr", Broken()):
            rc, out, _, _ = runner.execute([sys.executable, FAKE, "done"], GOOD_BRIEF, self.work, 30, dict(os.environ), True)
        self.assertEqual(rc, 0)
        self.assertIn("BLOCKERS: none", out)

    def test_fingerprint_sees_edits_to_untracked_files(self):
        import shutil as _shutil
        import subprocess as _sp
        if not _shutil.which("git"):
            self.skipTest("git not installed")
        _sp.run(["git", "init", "-q"], cwd=self.work, check=True)
        notes = self.work / "notes.txt"
        notes.write_text("one", encoding="utf-8")
        before = runner.worktree_fingerprint(self.work)
        self.assertIsNotNone(before)
        self.assertEqual(before, runner.worktree_fingerprint(self.work))
        notes.write_text("two", encoding="utf-8")
        self.assertNotEqual(before, runner.worktree_fingerprint(self.work))

    def test_claude_json_output(self):
        self.setup_backends(a=fake_backend("json", output="claude-json"))
        code, out, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        self.assertIn("**STATUS:** DONE", out)
        entry = json.loads(projects.resolve(self.work).runs_path.read_text().splitlines()[-1])
        self.assertEqual(entry["tokens"], {"input": 10, "output": 5, "cost_usd": 0.01})

    def test_model_and_mode_args(self):
        self.setup_backends(a=fake_backend("echo-args"))
        code, out, err = self.cli("run", "code", "--model", "big", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        self.assertIn('["--model", "big", "rw"]', out)

    def test_route_step_agent_and_env(self):
        b = fake_backend("echo-args")
        b["agent_args"] = ["agent", "{agent}"]
        b["env"] = {"OR_TEST_BASE": "b", "OR_TEST_SHARED": "backend"}
        self.write_global({"backends": {"a": b}, "kinds": {"code": {"mode": "write", "graph": False, "route": [
            {"backend": "a", "agent": "reviewer", "env": {"OR_TEST_SHARED": "step"}}]}}})
        code, out, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        self.assertIn('["agent", "reviewer"]', out)
        self.assertIn('ENV {"OR_TEST_BASE": "b", "OR_TEST_SHARED": "step"}', out)
        self.assertIn("a (agent reviewer) [write]", err)
        # --backend keeps the agent and env of the kind's own step for that backend.
        code, out, err = self.cli("run", "code", "--backend", "a", "--model", "m", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        self.assertIn('["--model", "m", "agent", "reviewer"]', out)
        self.assertIn('"OR_TEST_SHARED": "step"', out)

    def test_falls_back_to_second_account(self):
        self.write_global({
            "backends": {
                "acct-a": fake_backend("limit"),
                "acct-b": {"extends": "acct-a",
                           "command": [sys.executable, FAKE, "echo-args", "{model_args}", "{mode_args}"],
                           "env": {"OR_TEST_DIR": "~/.acct-b", "OR_TEST_PLAIN": "a~b"}},
            },
            "kinds": {"code": {"mode": "write", "graph": False,
                               "route": [{"backend": "acct-a"}, {"backend": "acct-b"}]}},
        })
        code, out, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0, err)
        self.assertIn("acct-a unavailable", err)
        self.assertIn('ENV {"OR_TEST_DIR": "%s/.acct-b", "OR_TEST_PLAIN": "a~b"}' % Path.home(), out)
        code, out, err = self.cli("stats")
        self.assertEqual(code, 0, err)
        self.assertIn("acct-b", out)

    def test_bad_brief_refused(self):
        self.setup_backends(a=fake_backend("done"))
        code, _, err = self.cli("run", "code", stdin="Task: only this")
        self.assertEqual(code, runner.EXIT_USAGE)
        self.assertIn("missing", err)

    def test_depth_guard(self):
        self.setup_backends(a=fake_backend("done"))
        with mock.patch.dict(os.environ, {runner.DEPTH_ENV: "1"}):
            code, _, err = self.cli("run", "code", stdin=GOOD_BRIEF)
        self.assertEqual(code, runner.EXIT_USAGE)

    def test_dry_run_includes_knowledge(self):
        self.setup_backends(a=fake_backend("done"))
        self.cli("remember", "run make check before pushing")
        code, out, _ = self.cli("run", "code", "--dry-run", stdin=GOOD_BRIEF)
        self.assertEqual(code, 0)
        self.assertIn("run make check before pushing", out)
        self.assertIn("## Brief", out)
        code, out, _ = self.cli("run", "code", "--dry-run", "--no-knowledge", stdin=GOOD_BRIEF)
        self.assertNotIn("make check", out)


class CliTests(Base):
    def test_misc_commands(self):
        for argv in (["init"], ["kinds"], ["config"], ["project"], ["project", "list"], ["knowledge"],
                     ["instructions"], ["stats"], ["stats", "--all"]):
            code, out, err = self.cli(*argv)
            self.assertEqual(code, 0, (argv, err))
        self.assertTrue(config.global_config_path().exists())


if __name__ == "__main__":
    unittest.main()
