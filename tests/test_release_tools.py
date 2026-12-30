#!/usr/bin/env python3
"""Offline release-tool checks; fake reviewer replies exercise the real gate."""

import argparse
import contextlib
import importlib.util
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import fresh_install
import live_reviewers
import sandbox

ROOT = Path(__file__).resolve().parent.parent
spec = importlib.util.spec_from_file_location("preflight", ROOT / "scripts" / "preflight-release.py")
preflight = importlib.util.module_from_spec(spec)
spec.loader.exec_module(preflight)

STUB = '''#!/usr/bin/env python3
import json, sys, time
from pathlib import Path
argv = sys.argv[1:]
provider = Path(sys.argv[0]).name
prompt = argv[argv.index('-p') + 1] if provider == 'copilot' else sys.stdin.read()
if provider == 'agy':
    prompt = json.loads(prompt)['message']['content']
finding = "[1] SEVERITY: BLOCKING\\n    FILE: average.py\\n    CLAIM: Wrong divisor.\\n    FAILS WHEN: A singleton raises division by zero."
text = finding if 'average.py' in prompt else 'NO FINDINGS'
if SLOW and 'average.py' in prompt:
    print('partial review output', flush=True)
    print('partial reviewer diagnostic', file=sys.stderr, flush=True)
    time.sleep(10)
if CLEAN:
    text = 'NO FINDINGS'
if provider == 'claude':
    print(json.dumps({'result': text, 'is_error': False, 'total_cost_usd': 0.01,
                      'usage': {'input_tokens': 2, 'cache_creation_input_tokens': 0,
                                'cache_read_input_tokens': 900, 'output_tokens': 40}}))
elif provider == 'agy':
    print(json.dumps({'event': 'init', 'init': {'model': 'fixture-model'}}))
    print(json.dumps({'event': 'result', 'result': {'response': text, 'status': 'SUCCESS',
                      'usage': {'input_tokens': 900, 'output_tokens': 40, 'thinking_tokens': 0,
                                'cache_read_tokens': 0, 'total_tokens': 940}}}))
elif provider == 'copilot':
    if 'average.py' in prompt:
        time.sleep(0.5)
    print(json.dumps({'type': 'assistant.message', 'data': {'content': text, 'model': 'fixture-model'}}))
    print(json.dumps({'type': 'result', 'exitCode': 0}))
    usage = {'modelMetrics': {'fixture-model': {'usage': {'inputTokens': 900, 'outputTokens': 40,
                                                          'cacheReadTokens': 0, 'reasoningTokens': 0}}}}
    Path(argv[argv.index('--usage-output-file') + 1]).write_text(json.dumps(usage))
elif provider == 'pi':
    usage = {'input': 900, 'output': 40, 'cacheRead': 0, 'cacheWrite': 0}
    print(json.dumps({'type': 'message_end', 'message': {'role': 'assistant', 'stopReason': 'stop',
                      'content': [{'type': 'text', 'text': text}], 'usage': usage}}))
    print(json.dumps({'type': 'agent_settled', 'aborted': False}))
else:
    print(json.dumps({'type': 'item.completed', 'item': {'type': 'agent_message', 'text': text}}))
    print(json.dumps({'type': 'turn.completed', 'usage': {'input_tokens': 900, 'output_tokens': 40}}))
'''


class ReleasePreflight(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        for name in (*preflight.MARKETS, *preflight.PLUGINS, preflight.PI_PACKAGE, "README.md",
                     *preflight.HOOK_FILES.values()):
            target = self.root / name
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(ROOT / name, target)
        for name in ("scripts/steer", *(f"bin/{platform}/steer" for platform in
                     ("darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"))):
            target = self.root / name
            target.parent.mkdir(parents=True, exist_ok=True)
            header = preflight.HEADERS.get(name)
            data = b"#!/bin/sh\n" if header is None else header[0].ljust(header[1]) + (header[2] or b"")
            target.write_bytes(data + b" fixture executable stamp abc1234")
            target.chmod(0o755)
        for name in preflight.BUNDLE_FILES:
            target = self.root / name
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text("fixture skill")
        self.expected = preflight.identity(self.root)
        self.digests = preflight.artifact_digests(self.root)
        self.skill_digests = preflight.artifact_digests(self.root, preflight.BUNDLE_FILES)

    def inspect(self):
        return preflight.inspect_checkout(self.root, self.expected, expected_digests=self.digests,
                                          expected_skill_digests=self.skill_digests, expected_stamp="abc1234")

    def test_checkout_and_missing_executable(self):
        self.inspect()
        (self.root / "bin/linux-arm64/steer").chmod(0o644)
        with self.assertRaisesRegex(ValueError, "not executable"):
            self.inspect()

    def test_readme_and_version_disagreement(self):
        (self.root / "README.md").write_text("marketplace add wrong/repository\nplugin install steer@wrong")
        with self.assertRaisesRegex(ValueError, "README marketplace"):
            self.inspect()
        path = self.root / preflight.PLUGINS[0]
        doc = json.loads(path.read_text())
        doc["version"] = "stale"
        path.write_text(json.dumps(doc))
        with self.assertRaisesRegex(ValueError, "differs"):
            preflight.identity(self.root)

    def test_missing_routing_and_audit_files_are_refused(self):
        for name in ("skills/steer/prompts/routing.md", "skills/steer-report/audit.md"):
            with self.subTest(name=name):
                path = self.root / name
                path.unlink()
                with self.assertRaisesRegex(ValueError, name):
                    self.inspect()
                path.write_text("fixture skill")

    def test_empty_published_hook_wiring_is_refused(self):
        for name in preflight.HOOK_FILES.values():
            with self.subTest(name=name):
                path = self.root / name
                original = path.read_text()
                path.write_text("{}")
                with self.assertRaisesRegex(ValueError, "hook wiring"):
                    self.inspect()
                path.write_text(original)

    def test_external_skill_symlinks_are_refused(self):
        with tempfile.TemporaryDirectory() as outside:
            target = Path(outside) / "audit.md"
            target.write_text("external skill")
            path = self.root / "skills/steer-report/audit.md"
            path.unlink()
            path.symlink_to(target)
            with self.assertRaisesRegex(ValueError, "outside the bundle"):
                self.inspect()

    def test_wrong_target_unstamped_executable_and_changed_launcher_are_refused(self):
        path = self.root / "bin/linux-arm64/steer"
        good = path.read_bytes()
        for data in (b"", (self.root / "bin/linux-amd64/steer").read_bytes(),
                     (self.root / "bin/darwin-arm64/steer").read_bytes()):
            with self.subTest(data=data):
                path.write_bytes(data)
                with self.assertRaisesRegex(ValueError, "not built for its target"):
                    self.inspect()
        path.write_bytes(good.replace(b"abc1234", b"def5678"))
        with self.assertRaisesRegex(ValueError, "lacks the candidate build stamp"):
            self.inspect()
        path.write_bytes(good)
        (self.root / "scripts/steer").write_text("changed launcher")
        with self.assertRaisesRegex(ValueError, "launcher bytes differ"):
            self.inspect()

    def test_source_other_than_a_repository_ref_is_refused(self):
        repository = self.expected[1]["repository"]
        for source in ("./", {"source": "url", "url": repository + ".git"},
                       {"source": "url", "url": "https://github.com/other/steer-skill.git", "ref": "release"}):
            with self.subTest(source=source):
                for name in preflight.MARKETS:
                    path = self.root / name
                    doc = json.loads(path.read_text())
                    doc["plugins"][0]["source"] = source
                    path.write_text(json.dumps(doc))
                with self.assertRaisesRegex(ValueError, "url source on the repository"):
                    preflight.identity(self.root)

    def test_stale_skill_contents_are_refused(self):
        for name in ("skills/steer/prompts/routing.md", "skills/steer-report/audit.md",
                     "hooks/mod/review.ts"):
            with self.subTest(name=name):
                path = self.root / name
                path.write_text("stale published skill")
                with self.assertRaisesRegex(ValueError, "skill or mod bytes differ"):
                    self.inspect()
                path.write_text("fixture skill")

    def test_private_repository_is_refused_before_clone(self):
        with patch.object(preflight, "urlopen", return_value=io.BytesIO(b'{"private":true}')), \
             patch.object(preflight.subprocess, "run") as clone:
            with self.assertRaisesRegex(ValueError, "not public"):
                preflight.preflight(self.root)
            clone.assert_not_called()

    def test_public_ref_is_checked_without_operator_git_settings(self):
        branches = []

        def clone(argv, **kwargs):
            env = kwargs["env"]
            self.assertNotIn("GIT_CONFIG_COUNT", env)
            self.assertNotIn("GH_TOKEN", env)
            self.assertEqual(env["GIT_CONFIG_GLOBAL"], os.devnull)
            self.assertEqual(env["GIT_CONFIG_NOSYSTEM"], "1")
            self.assertEqual(env["GIT_TERMINAL_PROMPT"], "0")
            self.assertIn("credential.helper=", argv)
            branches.append(argv[argv.index("--branch") + 1])
            self.assertNotEqual(Path(kwargs["cwd"]), ROOT)
            shutil.copytree(self.root, argv[-1])

        with patch.object(preflight, "urlopen", return_value=io.BytesIO(
                b'{"private":false,"default_branch":"main"}')), \
             patch.object(preflight.subprocess, "run", side_effect=clone), \
             patch.object(preflight.subprocess, "check_output", side_effect=lambda argv, **_:
                          "abc1234\n" if "--short=7" in argv else "fixture-sha\n"), \
             patch.dict(os.environ, {"GIT_CONFIG_COUNT": "1", "GH_TOKEN": "fixture-token"}):
            result = preflight.preflight(self.root, "release-fixture")
        self.assertEqual(branches, ["main", "release-fixture"])
        self.assertEqual(result["commit"], "fixture-sha")
        self.assertEqual(result["ref"], "release-fixture")
        self.assertEqual(result["listing"], "main")


class SandboxClaudeLogin(unittest.TestCase):
    def test_login_reaches_settings_env_and_leaves_with_the_run(self):
        with tempfile.TemporaryDirectory() as tmp:
            box = sandbox.Sandbox(Path(tmp), guarded=[], audit_log=Path(tmp) / "none",
                                  ledger_dir=Path(tmp) / "none")
            path = box.home / ".claude" / "settings.json"
            path.write_text(json.dumps({"hooks": {}}))
            with patch.dict(os.environ, {"CLAUDE_CODE_OAUTH_TOKEN": "tok"}, clear=True):
                box.write_claude_login()
            settings = json.loads(path.read_text())
            self.assertEqual(settings["env"], {"CLAUDE_CODE_OAUTH_TOKEN": "tok"})
            self.assertEqual(settings["hooks"], {})
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            box.drop_claude_login()
            self.assertEqual(json.loads(path.read_text()), {"hooks": {}})


class SandboxCopilotLogin(unittest.TestCase):
    def test_token_reaches_the_environment_and_no_copilot_file_is_copied(self):
        with tempfile.TemporaryDirectory() as tmp:
            with patch.dict(os.environ, {"GH_TOKEN": "tok", "COPILOT_HOME": "/operator/.copilot"},
                            clear=True):
                box = sandbox.Sandbox(Path(tmp), copilot=True, guarded=[],
                                      audit_log=Path(tmp) / "none", ledger_dir=Path(tmp) / "none")
                env = box.env(claude=False)
            self.assertEqual(env["COPILOT_GITHUB_TOKEN"], "tok")
            self.assertNotIn("COPILOT_HOME", env)
            self.assertFalse((box.home / ".copilot").exists())


class LiveReviewerRunner(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.build = tempfile.TemporaryDirectory()
        cls.steer = Path(cls.build.name) / "steer"
        subprocess.run(["go", "build", "-o", str(cls.steer), "."], cwd=ROOT / "cli", check=True)

    @classmethod
    def tearDownClass(cls):
        cls.build.cleanup()

    def cell(self, provider, clean=False, slow=False, state_override=None, git_override=None, runs=1):
        with tempfile.TemporaryDirectory() as scratch:
            root = Path(scratch)
            fakehome = root / "operator"
            (fakehome / ".codex").mkdir(parents=True)
            (fakehome / ".codex/auth.json").write_text("{}")
            token = fakehome / sandbox.AGY_TOKEN
            token.parent.mkdir(parents=True)
            token.write_text("fixture login")
            (fakehome / sandbox.PI_AGENT).mkdir(parents=True)
            (fakehome / sandbox.PI_AGENT / "auth.json").write_text("{}")
            bindir = root / "bin"
            bindir.mkdir()
            for name in live_reviewers.BINARIES.values():
                stub = bindir / name
                stub.write_text(STUB.replace("CLEAN", repr(clean)).replace("SLOW", repr(slow)))
                stub.chmod(0o755)
            args = argparse.Namespace(provider=provider, model="fixture-model", effort="low",
                                      output=root / "result", steer_bin=self.steer, timeout=2 if slow else 15, keep=False,
                                      runs=runs)
            extra = {}
            external = root / "operator-state"
            if state_override:
                extra = {state_override: str(external), "COMMIT_GATE_RUNS": "9",
                         "COMMIT_GATE_MODEL": "operator-model", "COMMIT_GATE_EFFORT": "high",
                         "COMMIT_GATE_TIMEOUT": "1"}
            git_env = {"PATH": os.environ["PATH"], "HOME": str(fakehome),
                       "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1", **sandbox.GIT_IDENTITY}
            operator = root / "operator-repo"
            hook_marker = root / "operator-hook-ran"
            head = None
            if git_override == "repository":
                operator.mkdir()
                subprocess.run(["git", "init", "-q", str(operator)], env=git_env, check=True)
                (operator / "average.py").write_text("operator file")
                (operator / "check.sh").write_text("operator check")
                subprocess.run(["git", "-C", str(operator), "add", "."], env=git_env, check=True)
                subprocess.run(["git", "-C", str(operator), "commit", "-qm", "operator commit"], env=git_env, check=True)
                (operator / "average.py").write_text("uncommitted operator change")
                head = subprocess.check_output(["git", "-C", str(operator), "rev-parse", "HEAD"], env=git_env)
                extra.update(GIT_DIR=str(operator / ".git"), GIT_WORK_TREE=str(operator),
                             GIT_INDEX_FILE=str(operator / ".git" / "index"))
            elif git_override == "hooks":
                hooks = root / "operator-hooks"
                hooks.mkdir()
                hook = hooks / "pre-commit"
                hook.write_text("#!/bin/sh\ntouch " + str(hook_marker) + "\n")
                hook.chmod(0o755)
                extra.update(GIT_CONFIG_COUNT="1", GIT_CONFIG_KEY_0="core.hooksPath", GIT_CONFIG_VALUE_0=str(hooks))
            with patch.object(sandbox, "REAL_HOME", fakehome), patch.dict(os.environ, {
                    "PATH": str(bindir) + os.pathsep + os.environ["PATH"],
                    "CLAUDE_CODE_OAUTH_TOKEN": "fixture-not-a-real-token",
                    "COPILOT_GITHUB_TOKEN": "fixture-not-a-real-token", **extra}), \
                    contextlib.redirect_stdout(io.StringIO()):
                code = live_reviewers.run_cell(args)
            result = json.loads((args.output / "result.json").read_text())
            if state_override:
                self.assertFalse(external.exists(), "cell wrote into operator-selected state")
            self.assertFalse(hook_marker.exists(), "cell executed operator hooks")
            if head is not None:
                self.assertEqual(head, subprocess.check_output(
                    ["git", "-C", str(operator), "rev-parse", "HEAD"], env=git_env))
                self.assertEqual(subprocess.check_output(
                    ["git", "-C", str(operator), "diff", "--cached"], env=git_env), b"")
            if slow:
                trace = sorted(args.output.glob("call-*"))[-1]
                self.assertIn("partial review output", (trace / "stdout.txt").read_text())
                self.assertIn("partial reviewer diagnostic", (trace / "stderr.txt").read_text())
            return code, result

    def test_every_provider_through_registered_gate(self):
        for provider in live_reviewers.BINARIES:
            with self.subTest(provider=provider):
                code, result = self.cell(provider)
                self.assertEqual(code, 0, result["failures"])
                self.assertEqual(result["ledger"][0]["reviewers"], 1)

    def test_copilot_panel_runs_overlap_in_private_homes(self):
        code, result = self.cell("copilot", runs=2)
        self.assertEqual(code, 0, result["failures"])
        self.assertEqual(result["ledger"][0]["reviewers"], 2)
        self.assertGreater(result["live_overlap_seconds"], 0)

    def test_copilot_reply_is_the_last_assistant_message(self):
        stdout = "\n".join(json.dumps(e) for e in (
            {"type": "user.message", "data": {"content": "average.py: the divisor is len(values)"}},
            {"type": "assistant.message", "data": {"content": "Reading average.py for its divisor."}},
            {"type": "assistant.message", "data": {"content": "[1] FILE: other.py CLAIM: style"}},
            {"type": "assistant.message", "agentId": "sub-1", "data": {"content": "average.py divisor note"}},
            {"type": "assistant.message", "data": {"content": ""}}))
        self.assertNotIn("average.py", live_reviewers.reply_text("copilot", stdout))
        self.assertIn("other.py", live_reviewers.reply_text("copilot", stdout))

    def test_private_home_calls_must_not_share_a_home(self):
        shared = {"private_home": "/private/shared-home"}
        for provider, var in live_reviewers.PRIVATE_HOME.items():
            failures = live_reviewers.check_private_homes([shared, dict(shared)], provider, Path("/sandbox"))
            self.assertTrue(any(f"per-run {var}" in f for f in failures), provider)
        failures = live_reviewers.check_private_homes([{"private_home": "/sandbox"}], "agy", Path("/sandbox"))
        self.assertTrue(failures)

    def test_clean_reply_cannot_pass_planted_defect_cell(self):
        code, result = self.cell("codex", clean=True)
        self.assertEqual(code, 1)
        self.assertTrue(any("did not block" in f for f in result["failures"]))

    def test_codex_isolation_and_prompt_transport_are_required(self):
        call = {"argv": ["exec", "--model", "fixture", "-"], "stdin_chars": 0, "returncode": 0}
        failures = live_reviewers.check_call(call, "codex", "fixture", "")
        self.assertTrue(any("isolation" in f for f in failures))
        self.assertTrue(any("transport" in f for f in failures))

    def test_deadline_retains_partial_output_and_interrupted_timing(self):
        code, result = self.cell("codex", slow=True)
        self.assertEqual(code, 1)
        call = result["calls"][-1]
        self.assertIsNone(call["returncode"])
        self.assertIn("interrupted", call["termination"])
        self.assertGreaterEqual(call["seconds_upper_bound"], 1)

    def test_environment_cannot_redirect_state_or_expand_panel(self):
        code, result = self.cell("codex", state_override="COMMIT_GATE_STATE_DIR")
        self.assertEqual(code, 0, result["failures"])
        self.assertEqual(len(result["calls"]), 2)

    def test_git_environment_cannot_change_operator_repository_or_run_hooks(self):
        for kind in ("repository", "hooks"):
            with self.subTest(kind=kind):
                code, result = self.cell("codex", git_override=kind)
                self.assertEqual(code, 0, result["failures"])


COPILOT_README = """## Install

For Copilot CLI:

```bash
copilot plugin marketplace add steer-sh/steer
copilot plugin install steer@steer-marketplace
```

## Update

For Copilot CLI:

```bash
copilot plugin marketplace update steer-marketplace
copilot plugin update steer@steer-marketplace
```

## Uninstall

```bash
claude plugin uninstall steer@steer-marketplace
copilot plugin uninstall steer@steer-marketplace
```

```bash
~/.steer/bin/steer uninstall --apply
```

## Development and reference
"""


class FreshInstallRunner(unittest.TestCase):
    def test_reads_each_harness_install_block_from_the_readme(self):
        readme = (ROOT / "README.md").read_text()
        self.assertEqual(fresh_install.install_commands(readme, "claude-code"), [
            "claude plugin marketplace add steer-sh/steer",
            "claude plugin install steer@steer-marketplace"])
        self.assertEqual(fresh_install.install_commands(readme, "codex"), [
            "codex plugin marketplace add steer-sh/steer",
            "codex plugin add steer@steer-marketplace"])

    def test_reads_each_harness_update_block_from_the_readme(self):
        readme = (ROOT / "README.md").read_text()
        self.assertEqual(fresh_install.install_commands(readme, "claude-code", "Update"), [
            "claude plugin marketplace update steer-marketplace",
            "claude plugin update steer@steer-marketplace"])
        self.assertEqual(fresh_install.install_commands(readme, "codex", "Update"), [
            "codex plugin marketplace upgrade steer-marketplace"])

    def test_an_update_moves_the_marketplace_clone_out_of_the_image_layer(self):
        program = fresh_install.script(["true"], "codex", "9.9.9", update=True)
        marketplace = fresh_install.MARKETPLACES["codex"]
        self.assertLess(program.index(f"mv {marketplace}.layer {marketplace}"), program.index("true"))
        self.assertNotIn(".layer", fresh_install.script(["true"], "codex", "9.9.9"))

    def test_an_update_reaches_the_hooks_through_the_session_start(self):
        program = fresh_install.script(["codex plugin marketplace upgrade m"], "codex", "9.9.9", update=True)
        armed = program.index(f"{fresh_install.STEER} check install --harness codex --scope global")
        self.assertLess(armed, program.index("codex plugin marketplace upgrade m"))
        self.assertIn('"$copy/scripts/steer" report cadence', program)
        self.assertNotIn("bin install", program)
        self.assertIn('"$copy/scripts/steer" bin install', fresh_install.script(["true"], "codex", "9.9.9"))

    def test_a_block_outside_install_is_not_read(self):
        readme = "## Install\n\nNothing.\n\n## Update\n\nFor Codex:\n\n```bash\ncodex x\n```\n"
        with self.assertRaises(ValueError):
            fresh_install.install_commands(readme, "codex")

    def test_reads_each_harness_uninstall_lines_from_the_readme(self):
        readme = (ROOT / "README.md").read_text()
        for harness, other in (("claude-code", "codex "), ("codex", "claude ")):
            commands = fresh_install.uninstall_commands(readme, harness)
            self.assertIn("~/.steer/bin/steer uninstall --apply", commands)
            self.assertTrue(any(c.startswith(fresh_install.CLIS[harness] + " plugin ") for c in commands))
            self.assertFalse(any(c.startswith(other) for c in commands), commands)

    def test_plugin_first_removes_the_plugin_before_the_uninstall(self):
        commands = ["~/.steer/bin/steer uninstall --apply", "codex plugin remove steer@m"]
        program = "\n".join(fresh_install.uninstall_lines("codex", commands, "plugin-first"))
        self.assertLess(program.index("codex plugin remove"), program.index("plugin removed"))
        self.assertLess(program.index("plugin removed"), program.index("uninstall --harness codex --apply"))
        self.assertNotIn("steer uninstall --apply", program)
        readme = "\n".join(fresh_install.uninstall_lines("codex", commands, "readme"))
        self.assertLess(readme.index("steer uninstall --apply"), readme.index("codex plugin remove"))
        steer = "\n".join(fresh_install.uninstall_lines("codex", commands, "steer-first"))
        self.assertLess(steer.index("uninstall --harness codex --apply"), steer.index("codex plugin remove"))

    def test_a_local_install_adds_the_staged_checkout(self):
        self.assertEqual(fresh_install.local_commands(
            ["claude plugin marketplace add steer-sh/steer", "claude plugin install steer@steer-marketplace"]),
            [f"claude plugin marketplace add {fresh_install.LOCAL_SOURCE}", "claude plugin install steer@steer-marketplace"])
        program = fresh_install.script(["true"], "codex", "9.9.9", local=True, removal=["echo removal"])
        self.assertLess(program.index("/src-ro"), program.index("true"))
        self.assertGreater(program.index("echo removal"), program.index("bin install"))

    def test_a_local_pi_install_clones_the_staged_checkout_over_git(self):
        self.assertEqual(fresh_install.local_commands(
            ["pi install git:github.com/steer-sh/steer@release", "pi remove git:github.com/steer-sh/steer"]),
            [f"pi install {fresh_install.PI_LOCAL_SOURCE}", f"pi remove {fresh_install.PI_LOCAL_SOURCE}"])
        program = fresh_install.script([f"pi install {fresh_install.PI_LOCAL_SOURCE}"], "pi", "9.9.9", local=True)
        self.assertLess(program.index("add -f bin"), program.index("git daemon"))
        self.assertLess(program.index("git daemon"), program.index("pi install"))
        self.assertIn(f"copy={fresh_install.PI_LOCAL_CLONE}", program)
        published = fresh_install.script(["pi install x"], "pi", "9.9.9")
        self.assertIn(f"copy={fresh_install.PI_CLONE}", published)
        self.assertNotIn("git daemon", published)

    def test_a_missing_harness_block_stops_before_any_container(self):
        readme = ("## Install\n\nFor Claude Code:\n\n```bash\nclaude x\n```\n\n"
                  "For Codex:\n\n```bash\ncodex x\n```\n\n## Update\n")
        args = argparse.Namespace(harness="all", update_from=None, local=False, uninstall=None,
                                  no_build=False, image="i", version="9.9.9", snapshot=None)
        with patch.object(fresh_install.subprocess, "run") as run, \
                patch("sys.stderr", new_callable=io.StringIO) as err:
            self.assertEqual(fresh_install.run_harnesses(args, readme, None), 2)
        run.assert_not_called()
        self.assertIn("For Pi:", err.getvalue())

    def test_reads_the_copilot_blocks_and_finds_its_copy(self):
        install = fresh_install.install_commands(COPILOT_README, "copilot")
        self.assertEqual(install, ["copilot plugin marketplace add steer-sh/steer",
                                   "copilot plugin install steer@steer-marketplace"])
        self.assertEqual(fresh_install.install_commands(COPILOT_README, "copilot", "Update"), [
            "copilot plugin marketplace update steer-marketplace",
            "copilot plugin update steer@steer-marketplace"])
        removing = fresh_install.uninstall_commands(COPILOT_README, "copilot")
        self.assertEqual(removing, ["copilot plugin uninstall steer@steer-marketplace",
                                    "~/.steer/bin/steer uninstall --apply"])
        self.assertNotIn("copilot plugin uninstall steer@steer-marketplace",
                         fresh_install.uninstall_commands(COPILOT_README, "claude-code"))
        self.assertIn(f"copy={fresh_install.COPILOT_COPY}\n", fresh_install.script(install, "copilot", "9.9.9"))
        local = fresh_install.script(fresh_install.local_commands(install), "copilot", "9.9.9", local=True)
        self.assertIn(f"copilot plugin marketplace add {fresh_install.LOCAL_SOURCE}", local)
        self.assertIn(f"copy={fresh_install.LOCAL_SOURCE}\n", local)
        removal = "\n".join(fresh_install.uninstall_lines("copilot", removing, "readme"))
        self.assertIn("~/.copilot/hooks/steer-*.json", removal)
        self.assertIn("~/.copilot/settings.json", removal)

    def test_a_pi_update_moves_no_marketplace(self):
        program = fresh_install.script(["pi update git:github.com/steer-sh/steer"], "pi", "9.9.9", update=True)
        self.assertNotIn(".layer", program)
        self.assertIn('"$copy/scripts/steer" report cadence', program)

    def test_the_script_requires_the_expected_version(self):
        program = fresh_install.script(["true"], "codex", "9.9.9")
        self.assertIn("~/.codex/plugins/cache/steer-marketplace/steer/9.9.9", program)
        self.assertIn('"steer 9.9.9 "*', program)


if __name__ == "__main__":
    unittest.main()
