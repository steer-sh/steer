# Authoring repository checks

A repository check is an executable test of repository content. `check.sh` at the
repository root is the single command that runs every blocking check; a harness
Stop hook runs it at the end of an agent's turn and blocks the turn while it
exits non-zero. Steer manages individual checks inside that oracle so each one
has a stable id, replayable proof and its own execution record.

## What belongs in the blocking tier

Put a check in `check.sh` only when its failure is always the code's fault and
always fixable by editing code in this turn:

- build, type check, and lint with warnings as errors
- unit and integration tests against local, deterministic fixtures
- searches for rules a linter cannot express

Keep these out. Run them by hand or in CI instead:

- anything that reaches the network, a live API, credentials, a device or a simulator
- anything that depends on the host's clock, time zone or locale
- long end-to-end suites and anything with a known flake
- a proxy for quality that an agent can game, such as a coverage number it reads

A check that fails for environmental reasons blocks turns the agent cannot clear.
When you are unsure whether a check is deterministic, keep it out.

## Runtime cost

The whole Stop run has one 300-second deadline. Order `check.sh` cheap and broad
first, expensive and narrow last. A slow oracle pushes the agent to reason
instead of verifying, so keep each managed check to seconds.

Use `set -euo pipefail`, and never pipe a test runner: `go test ./... | tail`
exits with the status of `tail`, so a failing suite reads as a pass.

## Representative failure cases

A check that has never failed is untested. Every managed check needs a
known-good case that passes and a defect case that fails with the diagnostic the
check exists to produce. The defect case reproduces the real defect: an
unrelated failure, such as a missing command or a build error elsewhere, does
not show that the check detects anything.

## Binding kinds

Declarations live in `.steer/checks/manifest.json`. Each has a stable `id` and
one binding kind:

- `script`: a repository-relative script that Steer runs. Use it for searches
  and for checks that no test runner reports on. A script that is executable
  and opens with a shebang runs under the interpreter it names, so the detector
  may be written in any language; every other script runs under bash. Windows
  has no shebang, so a script runs under bash there whatever its first line.
- `go-test`: retired. A declaration of this kind still loads, but nothing runs
  it, and every run of `check.sh` reports it until it is replaced. Write a
  script that runs the test and bind it with
  `steer check add <id> --script <path> --input <test file>`, which archives
  and replaces the `go-test` declaration.

`inputs` lists further repository-relative files that belong to the detector:
helpers, data files and fixtures. List every file the script sources or
calls; for a script that runs a test, list the test file and what the test
reads at run time. Production code under test is not a detector input.

## Cases

A check's cases live in `.steer/checks/cases/<id>.json`:

```json
{
  "version": 1,
  "cases": [
    {"name": "clean", "exit_code": 0, "provenance": "the fixed tree",
     "files": {"src/run.sh": "echo \"tests passed\"\n"}},
    {"name": "literal-count", "exit_code": 1, "diagnostic": "literal test count",
     "provenance": "the defect from the review of commit abc123",
     "files": {"src/run.sh": "echo \"42 tests passed\"\n"}}
  ]
}
```

Each case runs in its own temporary tree holding its `files` and a copy of the
detector (the script and its `inputs`). `setup` is an optional Bash script run
in the tree first, for state plain files cannot express, such as `git init`.
The repository itself is never written.

A defect case matches only when the check exits with its `exit_code` and prints
its `diagnostic`. A failed setup, a command that cannot run (exit 126 or 127),
or a timeout makes the case invalid: it proves nothing either way.

## Snapshot cases

When the defect lives in code too large to copy into `files`, such as a
package and its dependencies, start the case from a commit instead:

```json
{"name": "fixed", "exit_code": 0, "snapshot": "<full commit hash of the fix>",
 "provenance": "the fix in commit abc123"},
{"name": "omits-id", "exit_code": 1, "diagnostic": "missing field id",
 "snapshot": "<the same hash>",
 "patch": ".steer/checks/cases/resp-fields/omits-id.patch",
 "provenance": "the defect commit abc123 fixed"}
```

Replay writes the commit's tree into a temporary directory, copies the current
detector over it, applies the case's `patch`, runs `setup`, then runs the
check. The repository's work tree and index are never written. Make the patch
restore the defect in production code only, for example
`git diff <fix> <fix>^ -- <production paths>`: a patch that changes a detector
file makes the case invalid. A snapshot case takes no `files`.

Validation keeps each commit a case names under `refs/steer/snapshots/`, so
garbage collection does not remove it. A clone that lacks the commit reports
the case as snapshot unavailable. A patch that no longer applies is an
incompatible case: author it again. Neither satisfies an expected outcome, and
the previous receipt stays as history.

## A check that runs one test

A `script` check can run one test from the repository's suite, in any language.

- Put the test in its own test file, such as `pkg/steer_<id>_test.go`, and
  declare that file with `--input`. Replay copies the current detector over each
  case's tree, so a snapshot case runs the test file as it is now. A toolchain
  that compiles every test file of a package or crate together, such as Go's or
  Rust's, fails to build when another test in that file refers to code newer
  than the snapshot. A file of its own also keeps an edit to another test from
  making the check's validation stale. Keep the helpers the test calls in that
  file, and give the test and its helpers names no earlier snapshot declares,
  such as `TestSteerAdd`: a snapshot from before the file existed may still hold
  the original test, and two declarations of one name do not build.
- The script fails unless the bound test ran and passed. Many runners exit 0
  when a filter matches no test or the test skips: `go test -run` with no match
  prints a warning and exits 0, and so does a test that calls `t.Skip`. Run the
  test verbosely and require the runner's line that reports this test passed;
  without that line, exit non-zero. For Go:

  ```bash
  #!/usr/bin/env bash
  set -euo pipefail
  out=$(go test -count=1 -v -run '^TestSteerAdd$' ./pkg 2>&1) || { printf '%s\n' "$out"; exit 1; }
  printf '%s\n' "$out"
  grep -q '^--- PASS: TestSteerAdd ' <<<"$out" || { echo "TestSteerAdd did not run and pass" >&2; exit 1; }
  ```

  The anchor and the trailing space keep a subtest's indented line and a test
  such as `TestSteerAddition` from matching.
- Snapshot cases written for a retired `go-test` binding ran against a generated
  file holding only the declarations the test reached. As script cases they
  build the whole package, so they may need authoring again.

## Running checks from check.sh

`steer check init` writes a `check.sh` scaffold when the repository has none.
It never changes an existing `check.sh`: add the managed lines to its sequence
yourself. The scaffold resolves Steer from `STEER_BIN`, then from `PATH`, and
fails with an instruction when neither holds it; a missing Steer never skips
the checks.

- `"$steer" check exec --all` runs every `script` binding, one after another,
  from the repository root. A failing check does not stop the checks after it.
  It exits non-zero when any check did not pass.
- `go test ./...` runs a root Go module's suite; the scaffold adds it when the
  root holds a `go.mod`. A `check.sh` that still calls
  `"$steer" check go-test -- <args>` runs `go test <args>` with a notice to
  replace the line, and fails while the manifest declares a `go-test` check.

Let each line record its failure and continue, so one failing line does not
hide the others:

```bash
status=0
"$steer" check exec --all || status=1
go test ./... || status=1
exit "$status"
```

Each run appends one record per check to machine-local execution evidence:
passed, failed, error (the check or a command it calls could not run),
timeout, or not executed (the deadline came first, or the check is a retired
`go-test` declaration).
A passing `check.sh` alone never shows that a particular check ran.

## Running the oracle and adopting the repository

`steer check run` runs `check.sh` once, the way the Stop hook does: with bash
from the repository root, under a new run ID and one deadline for the whole
run (`--timeout`, 300 seconds by default), and records the aggregate outcome
apart from the per-check records. It then compares the declared checks with the
records under that run ID. A declared check with no record is recorded as not
executed. When `check.sh` passed without running a declared check, that is an
integration failure: the oracle does not call its executor, which says nothing
about the check's assertion. A zero-exit oracle also fails integration when a
declared check reports a nonpassing result. `check run` exits non-zero
unless `check.sh` passed and every declared check has a passing result.

Automatic runs need adoption. `steer check adopt [repo]` authorizes them for
the repository's resolved root on this machine. A linked worktree of an
adopted checkout is adopted with it and reads its validation receipts, unless
the worktree was unadopted itself; a clone at another path is not adopted. Adoption replays each declared check that has no current
receipt, then runs `check.sh` with isolated evidence that stays out of the
live records. It is refused unless every check validated and `check.sh`
passed with every declared check reported. Adoption survives later edits; a
check whose detector changed keeps running with stale validation.

Adoption trusts the repository, not one version of its scripts. A pull, merge
or checkout that changes `check.sh` or a detector runs the new code at the next
Stop, with no new approval. Adopt only a repository whose committers you would
let run code on this machine, and run `steer check unadopt` before you pull
from a source you do not trust.
`steer check unadopt [repo]` withdraws it and keeps all evidence.

One `check.sh` run at a time holds a repository. A run started while another
holds it does not execute; it is recorded as not executed, naming the run that
held the repository, and never counts as a pass.

## At the end of a turn

`steer check hook --harness <claude-code|codex|pi|copilot>` is the Stop hook, and
`steer check install --harness <claude-code|codex|pi|copilot> --scope <project|global>`
registers it. Copilot CLI's project runner is Claude Code's registration, which
Copilot runs too. Pi has no Stop event: Steer's Pi bridge sends the hook a Stop
payload at `agent_before_settle`, when a run completes and Pi is about to go
idle. A registration authorizes nothing by itself: the hook runs
`check.sh` only in an adopted repository. In an adopted
repository it runs `check.sh` for the root thread's Stop event; subagent Stop
events are ignored. While a Claude Code subagent of the session still runs, the
root Stop is not checked, because the tree holds that subagent's unfinished work;
the operator gets a notice. A failure blocks the turn and hands you the failing checks
and the tail of the output. An integration failure also blocks, and says that
no assertion failed. When the tree and the failure are unchanged since the
last block in the same session, the turn ends without another block: if the
failure is not yours to clear, say so and change nothing. A timeout, a run
already in progress, or a `check.sh` that could not run lets the turn end with
a notice to the operator.

## Commands

- `steer check init [repo]` creates an empty manifest and, when absent, the
  `check.sh` scaffold. It keeps existing files.
- `steer check exec (--all | <id>...)` runs script checks and records each
  outcome.
- `steer check add <id> --script <path> [--input <path>]...` replays the cases
  and declares the check only when every case matched.
- `steer check test <id>` replays a declared check's cases with its current
  detector. Run it after you edit the check, its inputs or its cases.
- `steer check list` shows the adoption, the latest `check.sh` run, and each
  check with its validation (current, stale with what changed since the
  receipt, or never validated) and its latest execution on this machine. A
  stale check keeps running.
- `steer check remove <id>` drops the declaration and keeps its cases and
  validation history.
- `steer check run [--timeout <duration>]` runs `check.sh` once and reports each
  declared check's result under that run.
- `steer check adopt [repo]` and `steer check unadopt [repo]` grant and withdraw
  this machine's authorization for automatic runs.
- `steer check install --harness <claude-code|codex|pi|copilot> --scope <project|global>`
  registers the Stop hook, and `steer check uninstall` with the same flags
  removes it. Neither changes an adoption or its evidence.
- `steer check hook --harness <claude-code|codex|pi|copilot>` answers a Stop payload on
  stdin in that harness's reply format.
- `steer check migrate [repo...] [--apply]` imports the approvals of a personal
  check gate as adoptions and replaces its Stop hook with this one. Without
  `--apply` it only reports what it would do.
- `steer check guide` prints this guide.
