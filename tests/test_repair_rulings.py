#!/usr/bin/env python3
"""Offline checks of tests/repair_rulings.py's round selection and command rewrite."""

import gzip
import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import repair_rulings  # noqa: E402


def deny_rows(tool_id, command, reason):
    """A Bash tool call and the gate's deny of it, as a session records them."""
    return [{"type": "assistant", "message": {"content": [
                {"type": "tool_use", "id": tool_id, "input": {"command": command}}]}},
            {"type": "user", "message": {"content": [
                {"type": "tool_result", "tool_use_id": tool_id,
                 "content": repair_rulings.DENY_PREFIX + reason + " red-teamed this commit"}]}}]


class RoundSelectionTest(unittest.TestCase):
    def test_round_ts_reads_the_named_firing_from_the_given_state(self):
        with tempfile.TemporaryDirectory() as tmp:
            rows = [{"chain_id": "c1", "firing": 1, "phase": "deny", "ts": 10},
                    {"chain_id": "c1", "firing": 3, "phase": "retry", "ts": 29},
                    {"chain_id": "c1", "firing": 3, "phase": "deny", "ts": 30},
                    {"chain_id": "c2", "firing": 3, "phase": "deny", "ts": 99}]
            (Path(tmp) / "adjudication.h.jsonl").write_text("".join(json.dumps(r) + "\n" for r in rows))
            self.assertEqual(repair_rulings.round_ts(tmp, "c1", 3), 30)
            self.assertEqual(repair_rulings.round_ts(tmp, "c1", 1), 10)
            with self.assertRaises(ValueError):
                repair_rulings.round_ts(tmp, "c1", 2)

    def test_commit_command_takes_the_deny_after_prefix_lines_and_rewrites_every_repo_path(self):
        rows = (deny_rows("t1", "git -C /app commit -F - round one", "3 reviewers")
                + deny_rows("t2", "git -C /app commit -F - three; ls /host/app /app/src/apps /apps /tmp/app /app+b /tmp/+/app '/app'", "firing 3"))
        with tempfile.TemporaryDirectory() as tmp:
            prefix = Path(tmp) / "p.jsonl.gz"
            with gzip.open(prefix, "wt") as fh:
                fh.write("".join(json.dumps(r) + "\n" for r in rows))
            start = {"prefix": str(prefix), "prefix_lines": 2}
            got = repair_rulings.commit_command(start, [Path("/host/app"), "/app"], Path("/box/app"))
        self.assertEqual(got, "git -C /box/app commit -F - three; ls /box/app /box/app/src/apps /apps /tmp/app /app+b /tmp/+/app '/box/app'")


if __name__ == "__main__":
    unittest.main()
