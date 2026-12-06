# Copilot CLI transcript fixtures

Each file here is an `events.jsonl` that Copilot CLI 1.0.121 wrote in a sandbox
home: `guard-bash.jsonl` and `guard-patch.jsonl` during `tests/block_delivery.py`
(a global and a project guard denying a call), `commit-deny.jsonl` and
`stop-repair.jsonl` during `tests/copilot_gates.py` (a commit-gate denial and a
check.sh Stop block). Every event is kept in its order with its ids and
timestamps. The sandbox root is replaced by `/sandbox`; the data of
`system.message`, `instruction.update`, `session.tool_baseline`, the usage
events and `session.shutdown` is replaced by `{"elided":true}`, a user message's
`transformedContent` by `[elided]`, and opaque provider fields (encrypted
reasoning, request and usage ids) are removed.
