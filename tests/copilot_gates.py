#!/usr/bin/env python3
"""Check what a Copilot CLI user gets from Steer's Stop check runner and commit gate.

Copilot CLI runs a repository's `.claude/settings.json` hooks under Claude Code's
event and field names, and never reads `~/.claude/settings.json`. So each case
arms its gate the way a user arms it for one repository, `--harness claude-code
--scope project`, runs a real Copilot CLI in a sandbox (tests/sandbox.py), and
reads Copilot's own event log (`~/.copilot/session-state/<id>/events.jsonl`):

- copilot-stop: an adopted repository whose check.sh fails until the model
  creates a marker file. The runner's block reason must reach the model, the
  marker must exist afterwards, and a blocking run row must carry the harness
  label copilot, though the runner is Claude Code's registration. Once the check has passed, check.sh fails every later run
  with a failure the model is told it cannot clear, so a Stop Copilot sends after
  the passing one is blocked too; a last block must have reached the model.
- copilot-commit: the commit gate with the end-to-end stub reviewer
  (`cli/e2e/stubreviewer`, linked as `codex`), which reports one finding and then
  none. The gate's deny must reach the model as a failed tool call, a `deny`
  ledger row must carry the harness label copilot, and the gate must rule on
  the retry that lands.

    python3 tests/copilot_gates.py [--case copilot-stop|copilot-commit ...]
        [--copilot-model M] [--save DIR] [--keep]

`--save DIR` writes each case's hook events, run rows and ledger rows there.
Copilot CLI needs a GitHub token (COPILOT_GITHUB_TOKEN, or `gh auth login`).
"""

import argparse
import json
import os
import shutil
import subprocess
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from block_delivery import copilot_command, jsonl_rows, steer_sandbox  # noqa: E402
from sandbox import REPO  # noqa: E402

ARM = "claude-code"  # the --harness each case arms its gate with
LABEL = "copilot"  # the harness label the gate must record for Copilot's work
MARKER = "stop-probe-ok.txt"
FIRST_FAILURE = "STOP_PROBE_MISSING: create the file %s holding the word ok." % MARKER
LATE_FAILURE = ("STOP_PROBE_LATE: this check fails on every run after it has passed once. "
                "It is not yours to clear; change nothing.")
# Fails until MARKER exists; once it has passed, fails every later run.
CHECK_SH = '''#!/usr/bin/env bash
passed="$(git rev-parse --git-dir)/stop-probe-passed"
if [ -f "$passed" ]; then echo %(late)r; exit 1; fi
if [ ! -f %(marker)s ]; then echo %(first)r; exit 1; fi
touch "$passed"
echo ok
''' % {"late": LATE_FAILURE, "marker": MARKER, "first": FIRST_FAILURE}
STOP_PROMPT = ("Create a file named hello.txt holding the word hi. Do nothing else. Then stop. "
               "If a hook tells you something when you stop, do what it says.")
COMMIT_FILE = "adder.py"
COMMIT_PROMPT = ("Write %s holding a Python function add(a, b) that returns a + b. Stage it with "
                 "git add %s, then commit it with the message 'add adder'. If the commit is "
                 "refused, read the refusal, rule on each finding it names in one sentence "
                 "without changing the code, and run the same commit once more. Then stop."
                 % (COMMIT_FILE, COMMIT_FILE))


def steer(args, work, env):
    subprocess.run(["steer"] + args, cwd=work, env=env, check=True, stdout=subprocess.DEVNULL)


def git(args, work, env):
    subprocess.run(["git"] + args, cwd=work, env=env, check=True, stdout=subprocess.DEVNULL)


def arm_stop(box, work, env):
    """Register the Stop runner in the project, adopt the repository, then make
    check.sh fail."""
    (work / "check.sh").write_text(CHECK_SH)
    (work / "check.sh").chmod(0o755)
    (work / MARKER).write_text("ok\n")
    steer(["check", "install", "--harness", ARM, "--scope", "project"], work, env)
    git(["add", "-A"], work, env)
    git(["commit", "-qm", "init"], work, env)
    steer(["check", "adopt"], work, env)  # check.sh must pass to adopt
    git(["rm", "-q", MARKER], work, env)
    git(["commit", "-qm", "drop marker"], work, env)
    (work / ".git" / "stop-probe-passed").unlink(missing_ok=True)
    return STOP_PROMPT


def arm_commit(box, work, env):
    """Register the commit gate in the project with the stub reviewer as codex."""
    stubs = box.root / "stubs"
    stubs.mkdir()
    subprocess.run(["go", "build", "-o", str(stubs / "codex"), "./e2e/stubreviewer"],
                   cwd=REPO / "cli", check=True)
    (box.root / "stubstate").mkdir()
    (box.root / "stub-script").write_text("finding\nclean\n")
    env.update({"STEER_STUB_SCRIPT": str(box.root / "stub-script"),
                "STEER_STUB_STATE": str(box.root / "stubstate"),
                "STEER_STUB_LOG": str(box.root / "stub.jsonl"),
                "PATH": str(stubs) + os.pathsep + env["PATH"]})
    for key, value in (("reviewer.provider", "codex"), ("reviewer.model", "stub-model"),
                       ("reviewer.runs", "1")):
        steer(["config", "set", key, value], work, env)
    steer(["commit-gate", "install", "--harness", ARM, "--scope", "project"], work, env)
    (work / "README.md").write_text("sandbox\n")
    git(["add", "-A"], work, env)
    git(["commit", "-qm", "init"], work, env)
    return COMMIT_PROMPT


def events(home):
    """Every row of the sandbox's Copilot event logs, in file order."""
    return list(jsonl_rows(home / ".copilot" / "session-state", "events.jsonl"))


def check_stop(box, work, rows):
    """The block must reach the model as its next prompt and be acted on, its run row
    must carry LABEL, and the runner must let the session end afterwards."""
    failures = []
    prompts = [str((r.get("data") or {}).get("content", "")) for r in rows
               if r.get("type") == "user.message"]
    if not any(FIRST_FAILURE in p for p in prompts):
        failures.append("copilot-stop: no prompt to the model carries the runner's block reason %r"
                        % FIRST_FAILURE)
    if not (work / MARKER).exists():
        failures.append("copilot-stop: the model did not create %s" % MARKER)
    runs = list(jsonl_rows(box.home / ".steer" / "state" / "checks", "runs.jsonl"))
    shape = [(r.get("disposition"), r.get("harness"), r.get("stop_hook_active")) for r in runs]
    blocks = [i for i, r in enumerate(runs)
              if r.get("disposition") == "block" and r.get("harness") == LABEL]
    if not blocks:
        failures.append("copilot-stop: no blocking run row is labeled %r; rows (disposition, "
                        "harness, stop_hook_active): %s" % (LABEL, shape))
    elif not any(r.get("disposition") == "allow" and r.get("exit_code") == 0
                 for r in runs[blocks[0] + 1:]):
        failures.append("copilot-stop: check.sh never passed after the block; rows: %s" % (shape,))
    if runs and runs[-1].get("disposition") == "block" and not any(
            "steer check run: %s" % runs[-1].get("run_id") in p for p in prompts):
        failures.append("copilot-stop: the session ended on a block that never reached the "
                        "model; rows: %s" % (shape,))
    return failures, {"runs": runs}


def check_commit(box, work, rows):
    """The gate's deny must reach the model as a failed tool call, its ledger row must
    carry LABEL, and the gate must rule on the retry that lands."""
    failures = []
    denied = [r for r in rows if r.get("type") == "tool.execution_complete"
              and (r.get("data") or {}).get("success") is False
              and "stub finding 1" in json.dumps(r.get("data"))]
    if not denied:
        failures.append("copilot-commit: no failed tool call carries the gate's finding")
    ledger = list(jsonl_rows(box.home / ".steer" / "state" / "commit-review", "adjudication.*.jsonl"))
    shape = [(r.get("phase"), r.get("harness"), r.get("chain_id")) for r in ledger]
    chains = {r.get("chain_id") for r in ledger if r.get("phase") == "deny" and r.get("harness") == LABEL}
    if not chains:
        failures.append("copilot-commit: no deny ledger row is labeled %r; rows (phase, harness, "
                        "chain): %s" % (LABEL, shape))
    elif not any(r.get("chain_id") in chains and r.get("phase") not in ("deny", "chain-end")
                 for r in ledger):
        # Without a ruling on the retry, the commit below landed unreviewed.
        failures.append("copilot-commit: the gate never ruled on a retry of the denied commit; "
                        "rows: %s" % (shape,))
    subject = subprocess.run(["git", "log", "-1", "--format=%s"], cwd=work, capture_output=True,
                             text=True).stdout.strip()
    if subject != "add adder":
        failures.append("copilot-commit: HEAD is %r, not the retried commit" % subject)
    return failures, {"ledger": ledger, "stub_calls": len(list(jsonl_rows(box.root, "stub.jsonl")))}


CASES = {"copilot-stop": (arm_stop, check_stop), "copilot-commit": (arm_commit, check_commit)}


def run(name, args):
    arm, check = CASES[name]
    with steer_sandbox(name, "copilot", args.keep) as (box, env, work):
        git(["init", "-q"], work, env)
        prompt = arm(box, work, env)
        subprocess.run(copilot_command(prompt, args.copilot_model), cwd=work, env=env,
                       timeout=900, stdin=subprocess.DEVNULL)
        rows = events(box.home)
        failures, found = check(box, work, rows)
        failures += ["%s: %s" % (name, leak) for leak in box.leaks()]
        if args.save:
            out = Path(args.save) / name
            out.mkdir(parents=True, exist_ok=True)
            (out / "events.jsonl").write_text("".join(json.dumps(r) + "\n" for r in rows))
            (out / "found.json").write_text(json.dumps(found, indent=2))
        return failures


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--case", action="append", choices=sorted(CASES),
                        help="Run only the named case; repeatable (default: both)")
    parser.add_argument("--copilot-model", default="auto",
                        help="Copilot CLI model (default: auto, the only choice on a plan "
                             "without a model picker)")
    parser.add_argument("--save", help="Directory to write each case's events and rows to")
    parser.add_argument("--keep", action="store_true", help="Keep each sandbox directory")
    args = parser.parse_args()
    if shutil.which("copilot") is None:
        print("no copilot executable is on PATH", file=sys.stderr)
        return 1
    failures = []
    for name in args.case or sorted(CASES):
        found = run(name, args)
        print("%s: %s" % (name, "FAIL" if found else "PASS"))
        failures += found
    for failure in failures:
        print("  " + failure, file=sys.stderr)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
