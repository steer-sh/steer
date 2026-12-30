# Copilot CLI instrument corpus

The files `TestInstrumentMatchesFixtureReplay` replays to pin the adapter's
instrument. The five recorded sessions are copies of the fixtures one directory
up, described in that README; the behaviour tests read those, so a case added
there does not read as a change to what the adapter emits.

`header-only.jsonl`, `malformed.jsonl` and `program-turns.jsonl` are written by
hand: a session holding only its `session.start`; unreadable lines and an event
without an id; and the user-role text no person typed (an agent-authored message,
an autopilot continuation, a Stop block's feedback), a `powershell` call, an
elided payload, an unknown event type and a working-directory change.
