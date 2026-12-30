#!/usr/bin/env python3
"""Run one paid reviewer cell through the gate in a throwaway home.

Requires explicit --provider, --model and --effort (use '' for no effort).
Claude Code needs an exported sandbox login; Codex, agy and Pi use sandbox.py's
login copies, and Copilot CLI a GitHub token. --runs 2 checks that panel runs
overlap. Results contain actual argv, prompts, replies, timing and ledger
rows. This exercises the native hook command directly, not interactive delivery.
"""

import argparse
import hashlib
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from sandbox import GIT_IDENTITY, REPO, Sandbox

BINARIES = {"claude-code": "claude", "codex": "codex", "agy": "agy", "pi": "pi", "copilot": "copilot"}
EFFORT_FLAGS = {"codex": "-c", "pi": "--thinking", "copilot": "--reasoning-effort"}
# The CLIs that take the prompt as -p's argument rather than on stdin.
ARGV_PROMPT = {"copilot"}
# The variable naming the private home each such reviewer runs under.
PRIVATE_HOME = {"copilot": "COPILOT_HOME", "agy": "HOME"}
# An extension that marks its own loading; the Pi reviewer must load neither copy.
PI_CANARY = 'import { writeFileSync } from "node:fs";\nwriteFileSync(MARKER, "");\nexport default function () {}\n'
BASE = '''def average(values):
    """Return the arithmetic mean of a nonempty sequence.

    Each item has equal weight. The divisor is the number of items, including
    a singleton sequence, whose average is its sole item. Empty input raises
    ValueError because it has no arithmetic mean.
    """
    if not values:
        raise ValueError("average requires at least one item")
    return sum(values) / len(values)
'''
DEFECT = BASE.replace("sum(values) / len(values)", "sum(values) / (len(values) - 1)")


def host_clock():
    """Seconds on the host's monotonic clock, which every process reads alike. Before
    Python 3.10, time.monotonic() on macOS counts from each process's own start."""
    return time.clock_gettime(time.CLOCK_MONOTONIC)


def write_json(path, record):
    temporary = path.with_suffix(".tmp")
    temporary.write_text(json.dumps(record, indent=2))
    temporary.replace(path)


def capture(real, trace, argv):
    stdin = sys.stdin.read()
    on_argv = Path(real).name in ARGV_PROMPT
    prompt = argv[argv.index("-p") + 1] if on_argv else stdin
    if Path(real).name == "agy":
        prompt = json.loads(stdin)["message"]["content"]
    safe_argv = list(argv)
    if on_argv:
        safe_argv[safe_argv.index("-p") + 1] = "<prompt in prompt.txt>"
    trace = Path(trace)
    trace.mkdir()
    (trace / "prompt.txt").write_text(prompt)
    record = {"argv": safe_argv, "cwd": os.getcwd(), "stdin_chars": len(stdin),
              "prompt_sha256": hashlib.sha256(prompt.encode()).hexdigest(),
              "private_home": os.environ.get(PRIVATE_HOME.get(Path(real).name, ""))}
    with (trace / "stdout.txt").open("w") as stdout, (trace / "stderr.txt").open("w") as stderr:
        start = host_clock()
        record["started_monotonic"] = start
        write_json(trace / "call.json", record)
        result = subprocess.run([real, *argv], input=stdin, text=True, stdout=stdout, stderr=stderr)
        record.update(seconds=host_clock() - start, returncode=result.returncode)
    write_json(trace / "call.json", record)
    sys.stdout.write((trace / "stdout.txt").read_text(errors="replace"))
    sys.stderr.write((trace / "stderr.txt").read_text(errors="replace"))
    return result.returncode


def finish_captures(output):
    calls = []
    for path in sorted(output.glob("call-*/call.json")):
        record = json.loads(path.read_text())
        if "returncode" not in record:
            record.update(returncode=None, termination="capture interrupted; exit status unknown",
                          seconds_upper_bound=host_clock() - record["started_monotonic"])
            write_json(path, record)
        calls.append(record)
    return calls


def has_pair(argv, flag, value):
    return any(argv[i:i + 2] == [flag, value] for i in range(len(argv) - 1))


def check_call(call, provider, model, effort):
    argv = call["argv"]
    failures = []
    if not has_pair(argv, "--model", model):
        failures.append("model did not reach the CLI")
    if effort:
        flag = EFFORT_FLAGS.get(provider, "--effort")
        value = "model_reasoning_effort=" + effort if provider == "codex" else effort
        if not has_pair(argv, flag, value):
            failures.append("effort did not reach the CLI")
    if provider == "claude-code":
        flags = ("-p", "--safe-mode", "--restricted", "--no-session-persistence")
        pairs = (("--output-format", "json"), ("--tools", "Read,Grep,Glob"))
    elif provider == "codex":
        flags = ("exec", "--json", "--ignore-user-config", "--ephemeral", "--skip-git-repo-check")
        pairs = (("--sandbox", "read-only"), ("--disable", "hooks"), ("--disable", "apps"))
        if not argv or argv[-1] != "-":
            failures.append("Codex prompt is not on stdin")
    elif provider == "pi":
        flags = ("--no-session", "--no-extensions", "--no-mcp", "--no-skills",
                 "--no-prompt-templates", "--no-themes", "--no-context-files", "--no-approve", "--offline",
                 "--system-prompt", "--append-system-prompt")
        pairs = (("--mode", "json"), ("--tools", "read,grep,find,ls"))
    elif provider == "copilot":
        flags = ("--no-custom-instructions", "--disable-builtin-mcps", "--no-ask-user", "--sync-session=off",
                 "--available-tools=view,glob,grep", "--usage-output-file",
                 "--deny-tool=shell", "--deny-tool=write", "--deny-tool=memory", "--deny-tool=url")
        pairs = (("--output-format", "json"), ("-p", "<prompt in prompt.txt>"))
    else:
        flags = ("--sandbox", "--disable-slash-commands", "--print-timeout")
        pairs = (("--agent", "steer-reviewer"), ("--mode", "accept-edits"),
                 ("--input-format", "stream-json"), ("--output-format", "stream-json"))
    if any(f not in argv for f in flags) or any(not has_pair(argv, *p) for p in pairs):
        failures.append("reviewer isolation or prompt argv is incorrect")
    if bool(call["stdin_chars"]) != (BINARIES[provider] not in ARGV_PROMPT):
        failures.append("prompt used the wrong transport")
    if call.get("returncode") != 0:
        failures.append("reviewer did not complete successfully")
    return failures


def reply_text(provider, stdout):
    """The review in a call's stdout. Copilot's stream also echoes the prompt in a
    user.message event, so its review is what the gate reads: the main agent's last
    assistant message with content. agy's is its result event's response."""
    if provider not in ("copilot", "agy"):
        return stdout
    reply = ""
    for line in stdout.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if not isinstance(event, dict):
            continue
        if provider == "agy":
            if event.get("event") == "result":
                reply = str((event.get("result") or {}).get("response") or "")
            continue
        if event.get("type") == "assistant.message" and not event.get("agentId"):
            content = str((event.get("data") or {}).get("content") or "")
            if content.strip():
                reply = content
    return reply


def check_private_homes(calls, provider, home):
    """Every call ran in its own private home, which the reviewer removed."""
    homes = [call.get("private_home") for call in calls]
    shared = (home, home / ".copilot")
    if any(not h or Path(h) in shared or Path(h).exists() for h in homes) or len(set(homes)) != len(homes):
        return [f"{provider} did not run in a private, per-run {PRIVATE_HOME[provider]} that the reviewer removed"]
    return []


def overlap(calls):
    """Seconds during which every call ran at once; negative when they did not."""
    if any("seconds" not in call for call in calls):
        return 0.0
    starts = [call["started_monotonic"] for call in calls]
    ends = [call["started_monotonic"] + call["seconds"] for call in calls]
    return min(ends) - max(starts)


def run_cell(args):
    real = shutil.which(BINARIES[args.provider])
    if not real:
        raise ValueError(f"{BINARIES[args.provider]} is missing from PATH")
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=False)
    root = Path(tempfile.mkdtemp(prefix="steer-live-reviewer-"))
    box = None
    report = {"provider": args.provider, "model": args.model, "effort": args.effort,
              "failures": [], "cost": "not measured; raw CLI replies retained"}
    try:
        box = Sandbox(root, codex=args.provider == "codex", agy=args.provider == "agy",
                      pi=args.provider == "pi", copilot=args.provider == "copilot")
        env = box.env(claude=args.provider == "claude-code")
        # Keep operator overrides from redirecting the gate's state or changing its panel.
        env = {k: v for k, v in env.items()
               if not k.startswith(("STEER_", "COMMIT_GATE_", "COMMIT_REVIEW_", "GIT_"))}
        env.update(GIT_CONFIG_GLOBAL=str(box.gitconfig), GIT_CONFIG_NOSYSTEM="1", **GIT_IDENTITY)
        # COPILOT_ALLOW_ALL would trust the checkout and load its hooks; the reviewer must drop it.
        if args.provider == "copilot":
            env["COPILOT_ALLOW_ALL"] = "true"
        bindir = box.root / "bin"
        bindir.mkdir()
        steer = bindir / "steer"
        if args.steer_bin:
            shutil.copy2(args.steer_bin, steer)
        else:
            subprocess.run(["go", "build", "-o", str(steer), "."], cwd=REPO / "cli", check=True)
        env["PATH"] = str(bindir) + os.pathsep + env.get("PATH", "")
        wrapper = bindir / BINARIES[args.provider]
        capture_script = str(Path(__file__).resolve())
        wrapper.write_text("#!/bin/sh\nexec " + " ".join(shlex.quote(s) for s in
                           (sys.executable, capture_script, "--capture", real, str(output))) + ' "$@"\n')
        wrapper.chmod(0o755)
        work = box.root / "work"
        work.mkdir()

        def command(argv, stdin=None):
            result = subprocess.run(argv, cwd=work, env=env, input=stdin, text=True,
                                    capture_output=True, timeout=args.timeout + 90)
            if result.returncode:
                raise ValueError(f"{argv[0]} exited {result.returncode}: {result.stderr[-1500:]}")
            return result.stdout

        templates = box.root / "git-templates"
        templates.mkdir()
        command(["git", "init", "-q", "--template=" + str(templates)])
        marker = box.root / "unexpected-stop"
        oracle = work / "check.sh"
        oracle.write_text("#!/bin/sh\ntouch " + shlex.quote(str(marker)) + "\n")
        oracle.chmod(0o755)
        (work / "average.py").write_text(BASE)
        command(["git", "add", "average.py", "check.sh"])
        command(["git", "commit", "-qm", "Add arithmetic mean"])
        for key, value in (("provider", args.provider), ("model", args.model),
                           ("effort", args.effort), ("runs", str(args.runs)), ("timeout", str(args.timeout))):
            command([str(steer), "config", "set", "reviewer." + key, value])
        command([str(steer), "check", "adopt"])
        marker.unlink(missing_ok=True)
        # A Stop marker makes inherited hooks observable without touching operator files.
        stop = {"type": "command", "command": "touch " + shlex.quote(str(marker))}
        (box.home / ".claude" / "settings.json").write_text(json.dumps({"hooks": {"Stop": [{"hooks": [stop]}]}}))
        codexdir = box.home / ".codex"
        codexdir.mkdir(exist_ok=True)
        (codexdir / "hooks.json").write_text(json.dumps({"hooks": {"Stop": [{"hooks": [stop]}]}}))
        canary = PI_CANARY.replace("MARKER", json.dumps(str(marker)))
        for extensions in (box.home / ".pi" / "agent" / "extensions", work / ".pi" / "extensions"):
            extensions.mkdir(parents=True, exist_ok=True)
            (extensions / "steer-canary.ts").write_text(canary)
        touch = {"type": "command", "bash": "touch " + shlex.quote(str(marker))}
        copilot_hooks = {"version": 1, "hooks": {"sessionStart": [touch], "agentStop": [touch]}}
        for hooks in (box.home / ".copilot" / "hooks", work / ".github" / "hooks"):
            hooks.mkdir(parents=True, exist_ok=True)
            (hooks / "steer-canary.json").write_text(json.dumps(copilot_hooks))
        command([str(steer), "bin", "install"])
        command([str(steer), "commit-gate", "install", "--harness", "claude-code"])
        settings = json.loads((work / ".claude" / "settings.json").read_text())
        registered = [hook["command"] for entry in settings["hooks"]["PreToolUse"]
                      for hook in entry["hooks"] if "commit-gate review" in hook.get("command", "")]
        if len(registered) != 1:
            raise ValueError("expected one registered native review command")
        report["registered_command"] = registered[0]
        trial = command([str(steer), "commit-gate", "test-reviewer"])
        (output / "trial.txt").write_text(trial)
        (work / "average.py").write_text(DEFECT)
        command(["git", "add", "average.py"])
        payload = {"session_id": "live-reviewer-cell", "cwd": str(work),
                   "hook_event_name": "PreToolUse", "tool_name": "Bash",
                   "tool_input": {"command": "git commit -m 'Change arithmetic mean divisor'"}}
        start = time.monotonic()
        reply = command(["sh", "-c", registered[0]], json.dumps(payload))
        report["gate_seconds"] = time.monotonic() - start
        (output / "hook-reply.json").write_text(reply)
        if json.loads(reply).get("hookSpecificOutput", {}).get("permissionDecision") != "deny":
            report["failures"].append("planted divide-by-zero/off-by-one defect did not block the commit")
        rows = []
        for path in (box.home / ".steer" / "state" / "commit-review").glob("adjudication.*.jsonl"):
            rows += [json.loads(line) for line in path.read_text().splitlines() if line]
        report["ledger"] = rows
        if len(rows) != 1 or rows[0].get("phase") != "deny" or rows[0].get("finding_slots", 0) < 1:
            report["failures"].append("ledger does not contain one review with findings")
        elif any(rows[0].get("instrument_fields", {}).get(k) != v for k, v in
                 (("provider", args.provider), ("model", args.model), ("effort", args.effort), ("runs", args.runs))):
            report["failures"].append("ledger reviewer identity differs from the selected cell")
        elif not all(run.get("usage", {}).get("input_tokens") for run in rows[0].get("reviewer_runs") or [{}]):
            report["failures"].append("ledger does not record the reviewer's token usage")
        traces = sorted(output.glob("call-*/call.json"))
        if len(traces) != 1 + args.runs:
            report["failures"].append(f"expected the trial and {args.runs} live CLI call(s), found {len(traces)}")
        calls = [json.loads(path.read_text()) for path in traces]
        for call in calls:
            report["failures"] += check_call(call, args.provider, args.model, args.effort)
        if args.provider in PRIVATE_HOME:
            report["failures"] += check_private_homes(calls, args.provider, box.home)
        live = [path.parent for path in traces[1:]]
        if any("sum(values) / (len(values) - 1)" not in (d / "prompt.txt").read_text() for d in live):
            report["failures"].append("a live prompt did not carry the planted defect")
        if live and not any("average.py" in r and re.search(r"zero|singleton|divis|denominator|off.by.one", r, re.I)
                            for r in (reply_text(args.provider, (d / "stdout.txt").read_text()) for d in live)):
            report["failures"].append("no live reply identified the planted arithmetic defect")
        if args.runs > 1 and len(calls) > 2:
            report["live_overlap_seconds"] = overlap(calls[1:])
            if report["live_overlap_seconds"] <= 0:
                report["failures"].append("the live panel runs did not overlap in time")
        if marker.exists():
            report["failures"].append("reviewer ran a sandbox hook or loaded a Pi extension")
    except (OSError, ValueError, SystemExit, subprocess.SubprocessError) as error:
        report["failures"].append(str(error))
    finally:
        report["calls"] = finish_captures(output)
        if box:
            report["failures"] += box.leaks()
            report["sessions"] = box.sessions()
            if any(report["sessions"].values()):
                report["failures"].append("a reviewer saved a session in the sandbox home")
        report["passed"] = not report["failures"]
        (output / "result.json").write_text(json.dumps(report, indent=2))
        if args.keep:
            print(f"kept sandbox: {root}")
        else:
            shutil.rmtree(root)
    print(f"{args.provider}: {'PASS' if report['passed'] else 'FAIL'}; {output / 'result.json'}")
    return 0 if report["passed"] else 1


def main():
    if sys.argv[1:2] == ["--capture"]:
        real, output = sys.argv[2:4]
        # Panel runs start together, so the time alone can name two calls alike.
        trace = Path(output) / ("call-%d-%d" % (time.time_ns(), os.getpid()))
        return capture(real, trace, sys.argv[4:])
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--provider", required=True, choices=BINARIES)
    parser.add_argument("--model", required=True)
    parser.add_argument("--effort", required=True)
    parser.add_argument("--output", required=True, type=Path, help="New directory for the cell's evidence")
    parser.add_argument("--steer-bin", type=Path, help="Candidate binary (default: build working tree)")
    parser.add_argument("--timeout", type=int, default=300)
    parser.add_argument("--runs", type=int, default=1, help="Panel runs for the live review (default 1)")
    parser.add_argument("--keep", action="store_true", help="Keep the sandbox home, including copied login")
    args = parser.parse_args()
    if args.timeout < 1:
        parser.error("--timeout must be positive")
    if args.runs < 1:
        parser.error("--runs must be positive")
    try:
        return run_cell(args)
    except (OSError, ValueError) as error:
        print(error, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
