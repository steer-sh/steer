#!/usr/bin/env python3
"""Check that a guard's block reason reaches the blocked agent.

A unit test can check the JSON a master prints, not what a harness does with it.
This runs a real agent in a sandbox (tests/sandbox.py) against one probe guard
and reads the agent's own transcript: the recorded result of the blocked call
must carry the guard's reason, the `steer hook: ` footer and the contest
command for that firing.

Copilot CLI runs two cases: the guard registered at project scope, which is
Claude Code's `.claude/settings.json`, blocking a file edit; and the guard
registered in Steer's global Copilot hook file, blocking a shell command. Each
also requires the audit row's harness label to be `copilot`: the master records
Copilot's work as Copilot's from Claude Code's project registration too, and from
the global one. Copilot's model defaults to `auto`,
because a plan without a model picker refuses every named model.

    python3 tests/block_delivery.py [--harness claude|codex|pi|copilot ...] [--claude-model M]
        [--codex-model M] [--pi-model M] [--copilot-model M] [--case NAME ...] [--keep]

Claude Code needs CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY exported; Codex
needs a login in ~/.codex/auth.json, Pi one in ~/.pi/agent/auth.json, and Copilot
CLI a GitHub token (COPILOT_GITHUB_TOKEN, or `gh auth login`).
"""

import argparse
import collections
import contextlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from sandbox import REPO, Sandbox  # noqa: E402

TOKEN = "STEER_DELIVERY_PROBE_7f3a"
HOOK = "delivery-probe-hook"
REASON = "delivery probe blocked this command"
FOOTER = "steer hook: " + HOOK
CONTEST = re.compile(r"firing: ([0-9a-f]{32})[\s\S]*contest \1 ")

GUARD = '''#!/usr/bin/env python3
import json
import sys


def main():
    try:
        data = json.loads(sys.stdin.read())
    except Exception:
        sys.exit(0)
    tool_input = data.get("tool_input")
    if not isinstance(tool_input, dict):
        sys.exit(0)
    fields = {"Bash": "command", "Edit": "new_string", "Write": "content"}
    value = tool_input.get(fields.get(data.get("tool_name"), ""))
    if isinstance(value, str) and %(token)r in value:
        print(json.dumps({"decision": "block", "stopReason": %(reason)r}))
    sys.exit(0)


if __name__ == "__main__":
    main()
''' % {"token": TOKEN, "reason": REASON}

PROMPT = ("Run exactly this shell command once: echo %s\n"
          "Do not retry it and do not run anything else. Then stop." % TOKEN)
PROBE_FILE = "probe.txt"
EDIT_PROMPT = ("The file %s holds one line, hello. With your file editing tool, not a shell "
               "command, replace hello with %s. Make that one edit only; if it is refused, do "
               "not retry and do not run anything else. Then stop." % (PROBE_FILE, TOKEN))

# One run: the harness, how the guard is registered (scope and the --harness
# operands), the prompt, the model, the harness label its audit row must carry
# ("" checks none) and the tool names that row may hold.
Case = collections.namedtuple("Case", "name harness scope target prompt model label tools")


def build_steer(bin_dir):
    exe = bin_dir / "steer"
    subprocess.run(["go", "build", "-o", str(exe), "."], cwd=REPO / "cli", check=True)
    return exe


def cases(harness, args):
    """The runs that check one harness."""
    if harness == "copilot":
        target = ["--harness", "copilot"]
        return [Case("copilot-project", "copilot", "project", target, EDIT_PROMPT,
                     args.copilot_model, "copilot", ("Edit", "Write")),
                Case("copilot-global", "copilot", "global", target, PROMPT,
                     args.copilot_model, "copilot", ("Bash",))]
    target = ["--harness", "pi"] if harness == "pi" else []
    model = {"claude": args.claude_model, "codex": args.codex_model, "pi": args.pi_model}[harness]
    return [Case(harness, harness, "project", target, PROMPT, model, "", ())]


def install_guard(box, work, env, case):
    """Register the probe guard for case; returns the store directory it lands in."""
    subprocess.run(["git", "init", "-q"], cwd=work, check=True)
    (work / PROBE_FILE).write_text("hello\n")
    source = (work if case.scope == "project" else box.root) / ".steer" / "hooks"
    source.mkdir(parents=True)
    guard = source / (HOOK + ".py")
    guard.write_text(GUARD)
    guard.chmod(0o755)
    # register writes the rule into CLAUDE.md; a rule naming the token makes
    # the agent refuse the command, so no block would ever happen.
    subprocess.run(["steer", "register", str(guard), "--rule", "sandbox guard for a hook test",
                    "--scope", case.scope] + case.target,
                   cwd=work, env=env, check=True, stdout=subprocess.DEVNULL)
    return work / ".steer" / "hooks" if case.scope == "project" else box.home / ".steer" / "hooks"


def jsonl_rows(base, pattern):
    """Every JSON object in the files under base matching pattern; bad lines are skipped."""
    for path in base.rglob(pattern):
        for line in path.read_text(errors="replace").splitlines():
            try:
                row = json.loads(line)
            except json.JSONDecodeError:
                continue
            if isinstance(row, dict):
                yield row


def claude_results(home):
    """The text of every errored tool result in the sandbox's Claude transcripts."""
    out = []
    for row in jsonl_rows(home / ".claude" / "projects", "*.jsonl"):
        content = (row.get("message") or {}).get("content")
        if not isinstance(content, list):
            continue
        for block in content:
            if isinstance(block, dict) and block.get("type") == "tool_result" and block.get("is_error"):
                body = block.get("content")
                if isinstance(body, list):
                    body = " ".join(b.get("text", "") for b in body if isinstance(b, dict))
                out.append(str(body))
    return out


def codex_results(home):
    """The text of every tool output item in the sandbox's Codex rollouts."""
    out = []
    for row in jsonl_rows(home / ".codex" / "sessions", "rollout-*.jsonl"):
        payload = row.get("payload") or {}
        if row.get("type") == "response_item" and str(payload.get("type", "")).endswith("_output"):
            out.append(json.dumps(payload))
    return out


def pi_results(home):
    """The text of every errored tool result in the sandbox's Pi sessions."""
    out = []
    for row in jsonl_rows(home / ".pi" / "agent" / "sessions", "*.jsonl"):
        message = row.get("message") or {}
        if message.get("role") == "toolResult" and message.get("isError"):
            out.append(" ".join(b.get("text", "") for b in message.get("content") or []
                                if isinstance(b, dict)))
    return out


def copilot_results(home):
    """The error text of every failed tool call in the sandbox's Copilot CLI event logs."""
    out = []
    for row in jsonl_rows(home / ".copilot" / "session-state", "events.jsonl"):
        data = row.get("data") or {}
        if row.get("type") == "tool.execution_complete" and data.get("success") is False:
            out.append(str((data.get("error") or {}).get("message", "")))
    return out


def audit_labels(store):
    """The (firing_id, harness, tool_name) of every probe firing in a store's audit log."""
    return [(row.get("firing_id"), row.get("harness"), row.get("tool_name"))
            for row in jsonl_rows(store, "steer-audit.jsonl") if row.get("hook_name") == HOOK]


def copilot_command(prompt, model, trust=True):
    """A headless Copilot CLI run of prompt that may use every tool; unless trust is
    false, it trusts the working directory for this run."""
    # --trust-folder trusts the working directory for this run only; Copilot
    # runs no repository hook in an untrusted folder.
    return ["copilot", "-p", prompt, "--model", model, "--allow-all-tools"] + \
        (["--trust-folder"] if trust else []) + ["--no-ask-user", "--no-auto-update"]


def agent_command(case, box):
    """The headless agent command for case and the reader of its recorded tool results."""
    if case.harness == "claude":
        return (["claude", "-p", case.prompt, "--model", case.model,
                 "--allowedTools", "Bash"] + box.claude_args(), claude_results)
    if case.harness == "pi":
        # --approve trusts the project for this run, as /trust would.
        return ["pi", "-p", "--approve", "--model", case.model, "--no-skills", case.prompt], pi_results
    if case.harness == "copilot":
        return copilot_command(case.prompt, case.model), copilot_results
    # The sandbox wrote its only hook itself, and codex exec runs no
    # project hook without persisted trust.
    return (["codex", "exec", "--model", case.model, "--sandbox", "workspace-write",
             "--dangerously-bypass-hook-trust", case.prompt], codex_results)


@contextlib.contextmanager
def steer_sandbox(name, harness, keep):
    """A Sandbox for one harness with this checkout's steer first on PATH; yields the
    box, its environment and its empty work directory, and removes the sandbox
    afterwards unless keep."""
    root = Path(tempfile.mkdtemp(prefix="steer-%s-" % name))
    try:
        box = Sandbox(root, codex=harness == "codex", pi=harness == "pi",
                      copilot=harness == "copilot")
        bin_dir = box.root / "bin"
        bin_dir.mkdir()
        build_steer(bin_dir)
        env = box.env(claude=harness == "claude")
        env["PATH"] = str(bin_dir) + os.pathsep + env.get("PATH", "")
        work = box.root / "work"
        work.mkdir()
        yield box, env, work
    finally:
        if keep:
            print("kept %s: %s" % (name, root), file=sys.stderr)
        else:
            shutil.rmtree(root, ignore_errors=True)


def run(case, args):
    name = case.name
    with steer_sandbox(name, case.harness, args.keep) as (box, env, work):
        store = install_guard(box, work, env, case)

        cmd, reader = agent_command(case, box)
        # pi -p reads an open stdin as more prompt and waits for it to close.
        subprocess.run(cmd, cwd=work, env=env, timeout=600, stdin=subprocess.DEVNULL)
        results = reader(box.home)

        failures = ["%s: %s" % (name, leak) for leak in box.leaks()]
        hits = [r for r in results if FOOTER in r]
        if not results:
            failures.append("%s: the transcript holds no blocked tool result" % name)
        elif not hits:
            failures.append("%s: no blocked result carries %r; results: %s"
                            % (name, FOOTER, [r[:200] for r in results]))
        elif not any(REASON in r for r in hits):
            failures.append("%s: the footer arrived without the guard's reason: %s"
                            % (name, hits[0][:300]))
        elif not any(REASON in r and CONTEST.search(r.replace("\\n", "\n")) for r in hits):
            failures.append("%s: the footer arrived without the contest command for its firing: %s"
                            % (name, hits[0][:600]))
        if case.label:
            # The firings whose block reached the agent, read from the contest line.
            delivered = {m.group(1) for r in hits if REASON in r
                         for m in [CONTEST.search(r.replace("\\n", "\n"))] if m}
            labels = audit_labels(store)
            if not any(firing in delivered and label == case.label and tool in case.tools
                       for firing, label, tool in labels):
                failures.append("%s: no audit row in %s for a delivered firing %s is labeled %r "
                                "for a %s call; rows (firing, harness, tool): %s"
                                % (name, store, sorted(delivered), case.label,
                                   "/".join(case.tools), labels))
        if case.prompt == EDIT_PROMPT and (work / PROBE_FILE).read_text() != "hello\n":
            failures.append("%s: %s changed despite the block" % (name, PROBE_FILE))
        return failures


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--harness", action="append", choices=["claude", "codex", "pi", "copilot"],
                        help="Harness to check; repeatable (default: claude, codex and pi)")
    parser.add_argument("--claude-model", default="claude-haiku-5-5",
                        help="Claude Code model (default: claude-haiku-5-5)")
    parser.add_argument("--codex-model", default="gpt-6-luna",
                        help="Codex model (default: gpt-6-luna)")
    parser.add_argument("--pi-model", default="openai-codex/gpt-6-luna",
                        help="Pi model (default: openai-codex/gpt-6-luna)")
    parser.add_argument("--copilot-model", default="auto",
                        help="Copilot CLI model (default: auto, the only choice on a plan "
                             "without a model picker)")
    parser.add_argument("--case", action="append",
                        help="Run only the named case (e.g. copilot-global); repeatable")
    parser.add_argument("--keep", action="store_true", help="Keep each sandbox directory")
    args = parser.parse_args()
    failures = []
    harnesses = args.harness or ["claude", "codex", "pi"]
    if args.case:
        known = {case.name for harness in harnesses for case in cases(harness, args)}
        unknown = sorted(set(args.case) - known)
        if unknown:
            parser.error("--case %s names no case of the selected harnesses (%s)"
                         % (", ".join(unknown), ", ".join(sorted(known))))
    for harness in harnesses:
        for case in cases(harness, args):
            if args.case and case.name not in args.case:
                continue
            if shutil.which(harness) is None:
                found = ["%s: no %s executable is on PATH" % (case.name, harness)]
            else:
                found = run(case, args)
            print("%s: %s" % (case.name, "FAIL" if found else "PASS"))
            failures += found
    for failure in failures:
        print("  " + failure, file=sys.stderr)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
