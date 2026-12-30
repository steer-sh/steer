# Copilot CLI transcript fixtures

Each file here is an `events.jsonl` that Copilot CLI 1.0.121 wrote in a sandbox
home: `guard-bash.jsonl` and `guard-patch.jsonl` during `tests/block_delivery.py`
(a global and a project guard denying a call), `commit-deny.jsonl` and
`stop-repair.jsonl` during `tests/copilot_gates.py` (a commit-gate denial and a
check.sh Stop block). `subagent-bash.jsonl` is a session in which the root
agent ran `ls -la` through a synchronous `task` subagent, with a hook that only
recorded its payloads. The subagent's events sit in the root's file, each
carrying the subagent's top-level `agentId`. The subagent's own `preToolUse`
and `agentStop` hooks run with that id as `sessionId`; the root's
`subagentStop` hook runs with the root's `sessionId` and names the subagent in
`agentId`. Only the `agentStop` and `subagentStop` inputs name the root in
`parentAgentId`.
Every event is kept in its order with its ids and timestamps. The sandbox root
is replaced by `/sandbox` and the local user name in `ls` output by `user`; the data
of `system.message`, `instruction.update`, `session.tool_baseline`, the usage
events and `session.shutdown` is replaced by `{"elided":true}`, a user message's
`transformedContent` by `[elided]`, and opaque provider fields (encrypted
reasoning, request and usage ids) are removed.
