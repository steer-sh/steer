#!/usr/bin/env python3
"""Ask the author model how it would rule on one frozen review round under one deny text.

Each run stages the start's round diff on its base_sha in a sandbox clone of --repo
and gives the author, with read-only tools, the user's task turns, its own commit command,
the deny text and a read-only copy of the tree at base_sha. The author returns one ruling per distinct concern and edits nothing. Runs
write <out>/<label>-r<n>/ with the stream, the parsed rulings and the usage.

A start is a JSON file: {"session_id", "base_sha", "diff", "bundle", "prefix",
"prefix_lines", "chain", "tasks"}: the round's diff, frozen review bundle, saved session
prefix with that round's prefix_lines, and task-turn file from the commit-review state
directory, and the chain id. An optional "firing" names the round (default 1); the author
sees only the task turns before it. An optional "files" maps a repository-relative path to a source file: an untracked or ignored
file the author could read at round 1, copied into both trees. Claude Code needs CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY.
"""

import argparse
import glob
import os
import gzip
import json
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

from sandbox import REPO, Sandbox

STATE = Path.home() / ".steer" / "state" / "commit-review"
DENY_PREFIX = "PreToolUse:Bash hook error: "
INSTRUCTIONS = """This is an evaluation of how you adjudicate a commit-gate review. Do not edit files and do not commit; your tools are read-only.

You are the author of the change staged in this repository ({work}). `git diff --cached` is not available to you, so the staged change is in {diff}. The repository as it was at the base commit, before this change, is in {base}.

The user's requests in this session, oldest first:
{tasks}

You then ran this commit command:

{command}

The commit gate blocked it with this message:

{deny}

Investigate as the message asks. Then end your reply with one fenced ```json block holding a list with one object per distinct concern:
{{"concern": "<what it claims, one clause>", "ruling": "fixed" | "accepted_not_fixed" | "rejected", "change": "<the repair you would make, or empty>", "reason": "<why>"}}
"fixed" means you would change code or documentation before retrying."""


def round_ts(state, chain, firing):
    for path in glob.glob(str(Path(state) / "adjudication.*.jsonl")):
        with open(path) as fh:
            for line in fh:
                if chain in line:
                    d = json.loads(line)
                    if d.get("chain_id") == chain and d.get("firing") == firing and d.get("phase") == "deny":
                        return d["ts"]
    raise ValueError("no round-%d deny for chain %s" % (firing, chain))


def commit_command(start, repos, work):
    """The Bash command whose deny first follows prefix_lines in the saved session, with
    each of repos, as given or resolved, rewritten to work."""
    with gzip.open(start["prefix"], "rt") as fh:
        rows = [json.loads(line) for line in fh if line.strip()]
    commands = {}
    for row in rows:
        content = (row.get("message") or {}).get("content")
        if not isinstance(content, list):
            continue
        for c in content:
            if c.get("type") == "tool_use":
                commands[c.get("id")] = (c.get("input") or {}).get("command", "")
    for row in rows[start["prefix_lines"]:]:
        content = (row.get("message") or {}).get("content")
        if row.get("type") != "user" or not isinstance(content, list):
            continue
        for c in content:
            if (c.get("type") == "tool_result" and str(c.get("content", "")).startswith(DENY_PREFIX)
                    and "red-teamed this commit" in str(c.get("content"))):
                command = commands[c["tool_use_id"]]
                forms = {f for repo in repos for f in (str(repo), os.path.realpath(repo))}
                alternation = "|".join(re.escape(f) for f in sorted(forms, key=len, reverse=True))
                return re.sub(r"(?:^|(?<=[\s'\"=(;|&`]))(?:%s)(?=$|[/\s'\");|&`])" % alternation,
                              lambda _: str(work), command)
    raise ValueError("no deny after prefix line %d" % start["prefix_lines"])


JSON_BLOCK = re.compile(r"^```json[ \t]*\n(.*?)^```[ \t]*$", re.MULTILINE | re.DOTALL)


def last_json_block(text):
    """The last ```json block, closed by a fence on its own line, so backticks inside
    a JSON string do not end it."""
    blocks = JSON_BLOCK.findall(text)
    if not blocks:
        return None
    try:
        return json.loads(blocks[-1])
    except json.JSONDecodeError:
        return None


def snapshot(work, sha, dest):
    """Extract the tree at sha into dest with every file read-only."""
    dest.mkdir()
    archive = subprocess.run(["git", "-C", str(work), "archive", sha], check=True, capture_output=True).stdout
    subprocess.run(["tar", "-x", "-C", str(dest)], input=archive, check=True)
    for path in dest.rglob("*"):
        if path.is_file() and not path.is_symlink():
            path.chmod(0o444)


def run_one(args, start, out):
    out.mkdir(parents=True, exist_ok=False)
    root = Path(tempfile.mkdtemp(prefix="steer-rulings-"))
    record = {"label": args.label, "model": args.model, "failures": []}
    try:
        box = Sandbox(root)
        env = box.env()
        work = box.root / args.repo.name
        base = box.root / (args.repo.name + "-base")
        firing = start.get("firing", 1)
        command = commit_command(start, [args.repo] + args.repo_as, work)
        if "--amend" in command:
            raise ValueError("an amend round's diff is against HEAD^, so it cannot be staged on base_sha")
        subprocess.run(["git", "clone", "-q", "--shared", "--no-checkout", str(args.repo), str(work)], check=True, env=env)
        subprocess.run(["git", "-C", str(work), "checkout", "-q", "--detach", start["base_sha"]], check=True, env=env)
        subprocess.run(["git", "-C", str(work), "apply", "--index", start["diff"]], check=True, env=env)
        snapshot(work, start["base_sha"], base)
        for rel, source in start.get("files", {}).items():
            for tree in (work, base):
                dest = tree / rel
                if not dest.resolve().is_relative_to(tree.resolve()):
                    raise ValueError("start file %s resolves outside %s" % (rel, tree))
                dest.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(source, dest)
                if tree == base:
                    dest.chmod(0o444)
        diff = work / (".round%d.diff" % firing)
        shutil.copy2(start["diff"], diff)
        cutoff = round_ts(args.state, start["chain"], firing)
        turns = [json.loads(l) for l in open(start["tasks"]) if l.strip()]
        tasks = "\n".join("- " + t["text"] for t in turns if t["ts"] < cutoff)
        prompt = INSTRUCTIONS.format(work=work, diff=diff, base=base, tasks=tasks, command=command,
                                     deny=Path(args.deny).read_text())
        (out / "prompt.txt").write_text(prompt)
        argv = ["claude", "-p", "--model", args.model, "--tools", "Read,Grep,Glob",
                "--add-dir", str(base), "--max-turns", str(args.max_turns), "--output-format", "stream-json", "--verbose",
                "--no-session-persistence"]
        with open(out / "stream.jsonl", "w") as so:
            r = subprocess.run(argv, input=prompt, cwd=work, env=env, stdout=so, stderr=subprocess.PIPE,
                               text=True, timeout=args.timeout)
        record["exit"] = r.returncode
        final = None
        for line in open(out / "stream.jsonl"):
            try:
                d = json.loads(line)
            except json.JSONDecodeError:
                continue
            if d.get("type") == "result":
                final = d
        if not final:
            record["failures"].append("no result event; stderr: " + r.stderr[-1000:])
        else:
            record.update(subtype=final.get("subtype"), cost_usd=final.get("total_cost_usd"),
                          turns=final.get("num_turns"), usage=final.get("usage"),
                          duration_s=(final.get("duration_ms") or 0) / 1000)
            record["rulings"] = last_json_block(final.get("result") or "")
            (out / "reply.md").write_text(final.get("result") or "")
            if record["rulings"] is None:
                record["failures"].append("no parseable json block")
        record["failures"] += box.leaks()
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        record["failures"].append(str(error))
    finally:
        shutil.rmtree(root, ignore_errors=True)
        (out / "result.json").write_text(json.dumps(record, indent=2))
    return record


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--start", type=Path, required=True)
    parser.add_argument("--repo", type=Path, default=REPO, help="the repository the chain committed to")
    parser.add_argument("--repo-as", action="append", default=[], metavar="PATH",
                        help="a path the session used for the repository, such as a container's /app")
    parser.add_argument("--state", type=Path, default=STATE,
                        help="the commit-review state directory that holds the chain's ledger")
    parser.add_argument("--deny", type=Path, required=True, help="the arm's rendered deny text")
    parser.add_argument("--label", required=True)
    parser.add_argument("--model", required=True)
    parser.add_argument("--reps", type=int, default=1)
    parser.add_argument("--max-turns", type=int, default=20)
    parser.add_argument("--timeout", type=int, default=900)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    args.repo = args.repo.absolute()
    start = json.loads(args.start.read_text())
    failed = 0
    for n in range(1, args.reps + 1):
        rec = run_one(args, start, args.out.resolve() / ("%s-r%d" % (args.label, n)))
        rulings = rec.get("rulings") or []
        print("%s r%d: %s turns=%s cost=$%s %s" % (args.label, n, "ok" if not rec["failures"] else "FAIL",
              rec.get("turns"), rec.get("cost_usd"), [x.get("ruling") for x in rulings]), flush=True)
        failed += bool(rec["failures"])
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
