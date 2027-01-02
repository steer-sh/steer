# Writing this file

This is a public repository document. Include contributor-facing project guidance
only; keep private development workflows, personal context and internal discussions
out of this file.

CLAUDE.md is the operational map for this repository: where to find knowledge
that is expensive to reconstruct from the codebase, and when to consult it.

- Add or update an entry when a change affects a cross-component editing obligation,
  a non-obvious entry point, a build/verification workflow, or a storage/registration
  trap that would otherwise require reading several files to discover.
- Write the task trigger, the authoritative path or symbol, and the essential
  constraint. Prefer a short pointer over an implementation walkthrough.
- Put current component relationships, data flow and design invariants in
  [ARCHITECTURE.md](ARCHITECTURE.md); keep the trigger for reading them here.
  ARCHITECTURE.md is public and written for contributors: it describes the design
  and carries no instructions to its writer.
- Put decision rationale, rejected alternatives and superseded approaches in the
  relevant commit body/trailers. Neither document is a session log, a changelog,
  or a list of completed work.
- Read the owning code and relevant tests before asserting behavior. Update the
  existing entry in the same change; remove stale or duplicate claims. Link to
  machine-readable defaults, schemas and CLI help instead of copying them.
- If an addition becomes a detailed subsection, fold it into the relevant
  architecture section and retain only its navigation value here. An ordinary
  implementation change needs no CLAUDE.md addition.

# steer

Steer reviews commits, mines recurring failures, installs guards or instructions,
and reports recurrence. The Go CLI and bundled skills share contracts; a change
can affect both even when they live in different directories.

## Where to start

Read the linked architecture section before changing the corresponding boundary:

- Plugin packaging or setup: [distribution](ARCHITECTURE.md#distribution-and-installation).
  `scripts/steer` dispatches to `bin/<os>-<arch>/` builds, which `main` does not
  track. Both marketplace entries install the `release` branch, which a `v*` tag
  replaces through `.github/workflows/release.yml`; the tag must equal every
  manifest version, because a harness refreshes its copy only on a version change.
  `cli/internal/plugindist/` checks the four plugin/marketplace manifests and Pi's
  root `package.json` together, and the README's install commands against their
  repository and marketplace. Pi's package loads only `pi/steer-session.ts`; a
  generated `.pi/extensions/steer-*.ts` file stays the one owner of its channel.
  A skill runs every steer command as `<STEER_BIN> …`, which the agent writes as
  the launcher's absolute path, never as bare `steer` or a shell variable;
  `TestSkillCommandsStartWithTheLauncherPlaceholder` pins it.
  Before publishing, `python3 scripts/preflight-release.py [--ref <branch-or-tag>]`
  checks anonymous access and the published bundle against this candidate,
  including executable and skill bytes and contained support files; it stays outside `check.sh`.
  The working skills live under `skills/`, including `steer`, `steer-report`,
  `auto-steer` and `steer-setup`; there is no root generation `SKILL.md`.
  A harness runs skills and the launcher from its cached plugin copy, which an
  unchanged version does not refresh and `steer bin install` never touches. At
  SessionStart the newest copy ahead of the hooks runs `bin install`'s body
  (`installStable`, `cli/cmd/bin.go`) through `updateHooks` (`cli/cmd/report.go`),
  only where a global registration already calls `~/.steer/bin/steer`, so a new
  step in that body must stay inside the hook's timeout and print nothing to stdout;
  `posture.plugins` (`cli/internal/status/plugins.go`) compares each copy's binary
  with `~/.steer/bin/steer`. A removed plugin is read from `~/.steer/bin/source`
  (`steerbin.Sources`) against each harness's install record (`status.RemovedPlugins`),
  and its notice rides the gate through `gate.Config.OperatorNotice`.
  The Claude Code mod is the module `hooks/hooks.json` names under `modules`
  (`hooks/mod/`); it handles no tool or `classic.*` event, which
  `TestTheBundledModHandlesNoToolOrClassicEvent` and `scripts/check-mod.py` pin. A
  file it imports joins `MOD_FILES` in `scripts/preflight-release.py`. Codex refuses
  the `modules` key, so its manifest names `hooks/codex.json`: a change to the
  plugin's hooks goes into both files, which
  `TestCodexHooksAreTheClaudeHooksWithoutModules` pins.
- Harness support, paths, or migrations: [harnesses and storage](ARCHITECTURE.md#harnesses-and-storage).
  Start with `cli/internal/harness/` and `cli/internal/steerpath/`; registration
  adapters and shared stores have different ownership.
  Pi is optional (`harness.Optional`): help text offers it, but a status row
  names it only where Pi's agent directory exists (`~/.pi/agent`, or
  `PI_CODING_AGENT_DIR`, which Pi itself reads) or a Pi registration or evidence
  does (`harness.Unlisted`; a rules row needs a Steer rule in Pi's document), and a
  command naming no harness writes Pi files only where that directory exists. A new
  status reading or default write target must apply the same test.
  Copilot CLI is optional too and has guards, a global commit gate and a global
  Stop runner, each in a hook file Steer owns whole (`copilot.ownedFile`): its project scope is Claude
  Code's `.claude/settings.json` and `CLAUDE.md` (`cli/internal/copilot/`), so a
  project write or status row for it must not add a second registration.
  A hook invoked as Claude Code under Copilot's hook marker records `copilot`:
  a new hook entry point that records a harness takes `harness.Recorded`, and the
  runtime's `steer_harness` reads the same variable (pinned by
  `TestRuntimeRecordsCopilotForAClaudeHookCopilotRuns`).
  Codex hook writers share `cli/internal/codex/hooks.go`'s `save`; every mutation
  must pass its scope so project writes refuse symlinked configuration paths.
  Pi bridge mutations share `cli/internal/pi/registrar.go`'s
  `refuseLinkedBridge`; writes and removals must pass their scope to refuse
  project configuration links while retaining operator-selected global paths.
  Importing a personal check gate is `cli/cmd/check_migrate.go`: it reads the
  operator's harness files and never rewrites one without `--apply`.
- Guard/rule lifecycle or instruction synchronization: [guards and instructions](ARCHITECTURE.md#guards-and-instructions).
  Start with `cli/internal/claude/lifecycle.go`, `rules.go` and `sync.go`.
  `## Steer Rules` is derived from the manifest; change it through the lifecycle.
  A removal archives the fix first (`cli/internal/archive/`); a new removal path
  must pass `RemoveOptions` and archive unless this binary ships the copy
  (`ShippedCopy`).
  Self-protection is core, not a preset: `cli/internal/protection/` owns the guard
  and `Reconcile`, which `installStable`, `steer config set protection.self` and a
  global `hooks rebuild` call with `status.SetUpTargets`, never `GuardTargets`, so
  it registers no harness the user did not set up. A new protected path or a new
  steer command it reads changes `guard.py` and its tests together; the guard's
  `STEER_VALUE_FLAGS` table is pinned to the CLI's flags.
  A guard Steer ships declares its label, off command, sleepability and audit
  in `cli/internal/builtinguard/policy/`; a policy field the runtime reads is
  stamped by `manifestStamps` and listed in `manifestStampFields`.
  A new guard Steer ships (as `cli/internal/beforepr/`) declares a
  `builtinguard.Guard` and joins `builtinsetting.Settings`
  (`cli/internal/builtinsetting/`), which every reconcile entry point and the
  dashboard's settings write walk. A store guard is one file the master loads
  alone, so a guard Steer ships carries every helper it calls.
  `steer archive restore` (`cli/cmd/archive.go`) goes back through each tier's
  installer, so a change to an installer's refusals changes restore too.
- Guard execution or fixture mining: [runtime and fixtures](ARCHITECTURE.md#guard-runtime-and-fixtures).
  `cli/internal/guard/runtime.py` is embedded in generated masters. A CLI upgrade
  updates an installed master only through `steer hooks rebuild --scope <scope>`,
  which `steer bin install` runs for a stale global master alone;
  fixture runs must keep synthetic firings out of the live audit log, so they run
  a copy of the master in a `guard.Sandbox`.
  To probe a guard, use `steer test` or `tests/sandbox.py`; never pipe a payload
  into the installed master or run an agent against the real home. The runtime
  cannot tell that block from real work, so it lands in the live log as a firing
  and needs `steer audit exclude`.
- Check declarations, validation, execution, adoption or the Stop runner:
  [repository checks](ARCHITECTURE.md#repository-checks). Start with
  `cli/internal/checks/`. Its `guide.md` is embedded in the binary and is the
  authoring contract the skills cite, so a change to it needs a rebuild too.
  The `go-test` kind is retired but still loads; `cli/internal/checks/retired.go`
  owns the replacement text every reader prints, and a new reader of declarations
  must handle `KindGoTest` rather than run it.
- Commit review, reviewer settings, or outcome reconciliation:
  [commit gate](ARCHITECTURE.md#commit-gate-and-resolver). Start with
  `cli/internal/gate/`; its adapters own harness payloads and replies.
  Codex hook payloads can omit a nested shell workdir: select the repository
  explicitly with `git -C /absolute/path commit` when committing through code mode.
  A change to what `cc.PreflightDeny` refuses can change what
  `cli/internal/gate/cc/guidance.go` may teach; its test runs each quoted form
  through the preflight.
  `cli/cmd/commit_gate_guidance.go` selects the registered harness's guidance for
  SessionStart and SubagentStart; Codex adds an absolute `git -C` repository path.
  A Copilot CLI hook carries only `harness.CopilotHookEnv` (`Harness.HookEnv`), and
  Copilot reads a hook's context only from a top-level `additionalContext`.
  The API reviewer's key never goes in `~/.steer/config.json`; it lives in the
  variable `reviewer.api.key_env` names or in the file `internal/apikey/` owns, and
  only `steer reviewer key set` writes that file.
  The ledger backstop (`cli/internal/gate/stophook/`, run by `commit-gate backfill`
  at a root Stop and at a SubagentStop for that subagent's releases) reads only the `chain-end` rows `Engine.release` writes,
  so a new path that ends a blocked sequence, or hands findings without blocking, must
  go through `release`. Pi has no Stop hook: `cli/internal/pi/bridge_gate.ts` sends
  the backstop its Stop payload at `agent_before_settle` and owns Pi's turn ID and
  `stop_hook_active`.
  A new writer of the ledger shard takes `gate.LockLog`: `Ledger.Log` appends and
  `resolve.writeRows` renames over the file. A rewrite carries what reached the
  replaced file under `gate.LockSwap` (rename through carry, whole lines only), and
  `Log` checks for its row under that lock, so a new rewriter must do both or a row is
  lost or written twice.
  Claude subagent ledger recovery belongs in `cc.Harvest`, which reads child
  files by agent ID, including `SubagentHandback` reports in tool inputs;
  keep `cc.ReadLedgers` root-only for the Stop backstop. Claude Code's resolver hook
  sits on Stop and SubagentStop (`applyBackfillHook`); `relinkClaude` adds a missing
  SubagentStop entry to Steer's own resolver.
  Preview historical misses with `commit-gate backfill --reresolve` before
  adding `--apply`.
- Branch review (`steer review`, the `steer-review` skill):
  [branch review](ARCHITECTURE.md#branch-review). Start with
  `cli/internal/branchreview/` and `cli/internal/gate/branch.go`. Its rows live in
  `~/.steer/state/branch-review/`, never in the commit-review ledger and outside
  `statestore.Components`. In `gate/mine` only `mine.LoadReviewRows` and
  `mine.LoadBranchChains` (`cli/internal/gate/mine/branch.go`) read them. The
  review-findings corpus reads commit chains alone (`mine.LoadRows`); a
  branch-findings record is counted over branch reviews alone. A reader that scores
  a fix or freezes a baseline picks the chains by the record's corpus, through
  `corpusChains` or `EvidenceSet.BranchChains` (`chainsOf`), and coverage through
  `coversChannel` (`coverage.go`). Its
  prompt `prompts/branch-review.md` has its own pinned digest, and a change to branch
  diff assembly or finding parsing bumps `gate.BranchInstrumentSuffix`. Its
  `branch_reviewer.*` keys resolve through `settings.BranchConfig`, not `gate.WithFile`.
  The before-PR review gate (`cli/internal/beforepr/`) denies by `steer review
  covered` (`branchreview.Covers`), so a change to what a review row or ruling
  receipt records can change which pull requests it holds. Its `guard.py` only
  prefilters and runs `steer review before-pr`; what it reads in a command is
  `beforepr.Decide` (`request.go`), so the prefilter's words must stay a superset
  of what `Decide` can deny.
- Transcript ingestion, classification, or snapshots:
  [transcripts](ARCHITECTURE.md#transcripts-and-session-evidence).
  `cli/internal/transcript/` owns normalization; `cli/internal/report/` classifies
  events. Root sessions are the unit; subagent history and abandoned branches
  require adapter-specific handling.
  `cli/internal/sessions/Refresh` holds its per-host shard lock through the complete
  read-build-merge-save transaction; another snapshot writer must share that lock.
  The queue's transcript candidate reads only this host's shard, and only while
  `coverage.<host>.json` (`sessions.Coverage`) covers the query; `Refresh` writes
  that record after a complete build alone, so a new build path must do the same.
- Intervention records, eligibility, or scoring:
  [observations](ARCHITECTURE.md#interventions-and-observations).
  `cli/internal/gate/mine/` owns both corpus engines. Field counts describe
  recurrence; they cannot establish a fix's efficacy or justify retirement.
  Inventory mutations hold `mine.lockInventory` from loading records through
  `save`; locking only the final write still loses concurrent changes.
  A check-tier record's binding is frozen by `cli/internal/checkscope/`, which
  may read the harness adapters that `gate/mine` may not.
- Reading or judging a recorded guard firing or check.sh Stop block:
  [firing audits](ARCHITECTURE.md#firing-audits). Start with
  `cli/internal/firingaudit/` and `cli/cmd/audit.go`. The receipt stream in
  `cli/internal/adjudication/` is append-only, so a field a receipt must carry
  lands before the first receipt is written. A caller authors no identity:
  `Record` resolves the row and the continuation and copies the stamps. The
  installed guard's identity comes from the registered master through
  `claude.ReadMasterIdentity`, never from the manifest or the standalone guard.
- Queue, status, status line, or dashboard:
  [readers and controls](ARCHITECTURE.md#cadence-status-and-controls).
  `cli/internal/status/` owns shared phrasing; the TUI calls shared mutation
  functions. `status.HealthOf` is the one verdict the text view, `posture.health` and
  build notices read, so a new required reading adds its issue there. Registration, executable resolution and observed activity are
  distinct facts. A Claude Code mod can skip a registered hook; `posture.mods`
  (`cli/internal/mods/`) reads only the cache `steer mods inspect` writes.

## Changes that must travel together

- Steer-owned registrations: a new kind of registration Steer writes into a harness
  needs its relink in `repointRegistrations` (`cli/cmd/bin.go`) and its reader and
  removal in `uninstallItems` (`cli/cmd/uninstall.go`), or `bin install` strands it
  and `steer uninstall` leaves it behind.
- Ledger row phases: a new phase where a reviewer ran is read by `resolve`
  (`ExpectsLedger`, `anchorTS`, `chainIDs`, `handedChains`), `gate/mine`
  (`expectsLedger`, `rowAnchorTS`, `chainOpeningPhases`, chain `Terminal`) and
  `REVIEW_PHASES` in `tests/replay_reviewers.py`; one where none ran goes in
  `gate.NonReviewPhases`.
- Report index and details: `cli/internal/report/digest.go` and `index.go`, and
  Step 2a of `skills/steer-report/SKILL.md`; a shape change bumps `DigestVersion`.
- Status JSON: the projection `cli/internal/status/json.go` and the one documented
  copy in `skills/steer-report/SKILL.md`, whose `interventions[]` row fields and
  their `steer fix score --json` detail rows live in `skills/steer-report/audit.md`;
  `TestJSONContractIsStable` pins the contract and
  `TestContractNamesEveryFixWithinItsSizeCeiling` its size. The scenario builder
  `tests/scenarios/scenarios.py` emits the same three documents.
  Step 1 loads `audit.md` only when `interventions[]` or `hooks[]` holds a row or
  `telemetry.audit_firings` or `telemetry.check_blocks` is above zero, so a change
  to any of those fields changes when the audit runs. A skill names a file of its own as `./<name>`, which
  `TestSkillOwnFileReferencesResolve` resolves.
  `skills/steer/SKILL.md` names only the fields its Pre-flight reads.
  The check tier's share of it lives in `cli/internal/status/checks.go`.
- Past-finding ranking: `cli/internal/gate/mine/similar.go` serves the `closest:` list
  of `fix findings --undecided` and `fix search`; Step 2b of
  `skills/steer-report/SKILL.md` states both list sizes and the heading.
- Refresh queue: `cli/internal/cadence/refresh.go` and
  `skills/steer-report/SKILL.md`. Read version constants at their source.
- Live review file: the writer `cli/internal/gate/live.go` (`LiveReview`,
  `LiveVersion`), the mod's reader `hooks/mod/review.ts` (`parseLive`, `viewOf`) and
  its directory lookup `resolveRoot` in `hooks/mod/register.tsx`, which mirrors
  `statestore.Resolve`. An `outcome` is the ledger phase of the round's row, so a new
  phase where a reviewer ran needs its `end` call in the engine and its case in
  `endedKind`. A changed shape bumps `LiveVersion`; the mod draws nothing for a
  version it does not know.
- Fixture receipts: `cli/internal/claude/fixturestate.go` reads a guard store,
  `cli/internal/evidence/` resolves it into `mine.EvidenceSet`, and
  `cli/internal/gate/mine/guardfix.go` tests each record's frozen ownership
  before it uses one. `gate/mine` may read no store itself. A project-scope
  record reaches a receipt only in the checkout and on the host it froze at
  registration, so a new record field must be stamped in `SteerHookFacts`.
- Firing reading pass: the reader brief in `skills/steer-report/audit.md`, the pass in
  `skills/steer-report/reading.md` and the mechanism in `cli/internal/firingaudit/emit.go`.
  `queue --limit` is each reader's case cap and `show --max-bytes` the per-case
  allowance, so a pass keeps no running total and a change to what `Fit` withholds
  changes what a reader sees; `cli/internal/plugindist/reading_test.go` pins the
  bounds and the account the brief returns. `steer audit queue` counts the whole
  queue before `--limit`, and `Counts.Remaining` is the one wording for what a listing
  left. A receipt keeps the extent read (`InspectedSteps`) apart from the extent the
  lookup reached (`JoinSteps`).
- Continuation lookups: the neutral contract in
  `cli/internal/transcript/continuation.go`, each harness's reader beside its
  adapter, and the dispatch in `cli/internal/firingaudit/continuation.go`.
  A reader returns the granularity it achieved with its source anchors; adding
  one means teaching `Reach` what that harness's locators allow.
  The Stop block readers (`cc.StopBlock`, `codex.StopBlock`, `pi.StopBlock`,
  `copilot.StopBlock`) find a block by
  `checks.RunIDLine`, so the block reason's last line changes with them.
- Firing adjudications: the store `cli/internal/adjudication/` and its component
  name in `cli/internal/statestore/Components`. A corpus absent from that list never
  migrates. Its exclusion stream keys a guard row by `mine.RowDigest` and a check block by
  run; a change to how that digest reads a line orphans every recorded guard exclusion. A receipt states its subject: a guard judgment names its firing by the row's
  `firing_id` alone, a check judgment its run by `run_id`, and the identity it was
  made against is stored with it; `gate/mine` reads no receipt store.
- Guard source agreement: `cli/internal/claude/sourcecompare.go` holds the one
  comparison of a store's guard files against the copies a master embeds, and of
  the manifest's identity for each guard against the `STEER_HOOK_META` stamps
  (`stamps-differ`). `MasterCovers` (`cli/internal/claude/sync.go`) wraps it as
  the refusal sync depends on, and `cli/internal/status/status.go` runs it against
  each harness's registered master, so a change to its states changes both. The
  stamped fields are `manifestStamps` (`consolidation.go`), which writes and
  compares one set; a stamp a master lacks is unknown, not stale. It compares
  source, never the `hook_digest`: a digest is the generator's claim about the
  bytes it wrote.
- Check tier readings: `cli/internal/checks/state.go` is the one reader of a
  repository's check state, shared by the status snapshot, the refresh queue and
  `steer check list`. Adoption, registration, validation freshness and observed
  execution stay four separate facts.
- Audit row fields: the writer `cli/internal/guard/runtime.py`, the stamps
  `cli/internal/claude/consolidation.go` puts in `STEER_HOOK_META`, the Pi
  payload `cli/internal/pi/bridge_guards.ts` and the readers
  `cli/internal/gate/mine/session.go` and the mod's `hooks/mod/blocks.ts`, which
  also reads check `runs.jsonl` and `executions.jsonl` rows. A new field reaches rows only after
  `steer hooks rebuild --scope <scope>`, so every reader tests presence.
  The runtime's `steer_blocked_before` also reads `hook_name`, `session_id`,
  `file_path` and `repository` back as a block-once guard's state.
  `enforcement` is `block` or `slept`; a Go reader decides it through
  `mine.IsBlockRow`, so a new reader of the log must too.
- Review addendum: the manifest key in `cli/internal/claude/manifest.go`, the
  gate's HEAD reader `cli/internal/gate/addendum.go` and `mine.SteerAddendumFacts`
  decode one `review_addendum` shape. The stock `prompts/review.md` is never the
  review tier's target.
- Reviewed rules: `RuleEntry.Review` (`cli/internal/claude/manifest.go`), the
  gate's `reviewedRules` decoder (`cli/internal/gate/addendum.go`) and
  `textEntryFactsInScope` (`cli/internal/gate/mine/interventions.go`) decode one
  `rules.<id>.review` shape; `cli/internal/reviewpath/` is the one path grammar.
  The reviewer's guidance lives in the block preamble, never in `prompts/review.md`.
  A function that branches on `tier.Instruction` or `tier.Review` must say what a
  reviewed rule does there; `TestEveryTierBranchDecidesTheReviewedRule`
  (`cli/cmd/tier_coverage_test.go`) pins it, and a new tier extends that test.
- Report pass decision points: `skills/auto-steer/SKILL.md` runs the pass in
  `skills/steer-report/` and replaces each point where it asks, offers or waits.
  A new or moved step, question or offer there, or in the `steer` skill's install
  workflow, needs its answer in the auto skill's policy.
- Generation behavior: bump `prompt_version` in `skills/steer/SKILL.md`.
  That includes `skills/steer/prompts/routing.md`, which `/steer-report` also
  reads; its rung names are pinned to `cli/internal/tier` by a plugindist test.
  Review templates have separate pinned digests in `cli/internal/gate/`.
- Transcript normalization: each adapter's `Instrument` is pinned by replay of
  its `testdata/instrument/` corpus. Classification changes also affect
  `report.ParserInstrument`; see the architecture section before changing either.
- Working directory flag: `-C` (`enterWorkDir`, `cli/cmd/root.go`) changes directory
  in the root's `PersistentPreRunE`, which cobra skips for a subcommand declaring its
  own, so such a command must call it. The self-protection guard reads a `steer`
  operand against that directory (`steer_positionals`). The skills act in another
  repository through `-C` only where `steer uncommitted` (`cli/cmd/uncommitted.go`)
  lists nothing; a new project file Steer writes joins `steerOwnedPathspecs`.
- Harness targets: `status.GuardTargets` (`cli/internal/status/targets.go`) decides
  which harnesses a command naming none writes to; `currentRegistrars`
  (`cli/cmd/harness.go`) and the dashboard's actions both call it, so a new
  writing command or action takes it rather than every installed harness.
- Pi bridges: each bridge body calls `steerRecordLoad(pi)` from its default export
  and has its digest in `currentDigest` (`cli/internal/pi/load.go`); a bridge
  without both reads unknown in status forever, and `pi.RefreshBridges` never
  rewrites it.
- Sleep records: the writer `cli/internal/sleep/` (`Record`, `Version`, `Path`) and
  its readers, the runtime's `steer_sleeping` (`cli/internal/guard/runtime.py`), the
  Stop runner's `sleep.Find` and the mod's `parseSleep` (`hooks/mod/sleep.ts`, its
  path in `pollSleeps`), decode one record shape and one path. The mod runs
  `steer sleep` and `steer wake` with the arguments `hooks/mod/fixband.tsx` builds. A changed
  shape bumps `sleep.Version` and the runtime's `STEER_SLEEP_VERSION` together:
  `status.SleepRefusal` reads that constant from each registered master
  (`claude.ReadMasterFile`), and `steer sleep guard` refuses while a master that
  runs the guard lacks it. The self-protection guard's `sleep_entry`
  (`cli/internal/protection/guard.py`) closes the directory, and a new sleep
  command or flag joins its `evaluate_steer_invocation` and `STEER_VALUE_FLAGS`.
  A new Stop disposition joins every reader of `OracleRun.Disposition`
  (`LatestRuns`, `IsStopBlock`, the mod's `parseCheckRun` callers).
- Display wording: use shared `status`/`styles` helpers and check
  `cli/internal/status/vocabulary_test.go`. Stored tokens and human labels have
  different compatibility obligations.

## Branches and merges

All changes reach `main` through a pull request; a ruleset requires both `check.yml`
jobs, and the guard `.steer/hooks/no-direct-main-hook.py` blocks a commit on or push
to `main` earlier. A clone needs `steer hooks sync --scope project` to run that guard.
The maintainer's branches merge with a merge commit (`gh pr merge --merge
--delete-branch`) because trailers cite commit hashes; a contributor's pull request
is squash-merged. A release tag goes on the merged commit on `main` after its push
run of `check.yml` passes.

## Build and verification

Run `./check.sh` before reporting a change complete. It checks gofmt, builds,
vets, fails on staticcheck's U1000 unused-code report (a `tool` in `cli/go.mod`,
merged over the default and Windows targets with the `e2e` tag), runs `govulncheck` (the `tool` in `cli/go.mod`; it reads vuln.go.dev; a
finding prints a warning and does not fail the run) and Go tests, then `scripts/revert-test.py`: each Go test added since
the upstream branch must fail under some variant of the change, and
`// pins existing behaviour` in a test's doc comment exempts it. A test moved
unchanged between files of one package is not added (`moved_tests`). A test it accepted
is judged again only when its package's test-side files or the checker change
(`.git/revert-test/accepted`), so unpushed commits do not slow later runs. Its per-test
evidence (deciding variant, failure excerpt, diffs, full output) is written to
`.git/revert-test/<key>.json`, and the console names the file. It copies the module
to one scratch path per worker per worktree (`REVERT_TEST_WORKERS`, default up to four)
and holds `.git/revert-test/lock` for the whole run; its go commands use the
`gocache` and `gotmp` directories beside that lock, never the shared Go cache,
and a run that compiles variants removes the entries older than an hour that it did not use. Two runs in one worktree are
serialized and a blocked run fails naming the lock. Workers run the new tests of
different variants at once; a decisive failure counts only after it happens again with
no other variant running, and evidence records one that does not as unconfirmed.
The variant kinds, their caps and the time budget are in the script's docstring; a
run that the budget stops before it finishes records no pass. A CI checkout has no
upstream, so `check.yml` runs `scripts/ci-revert-base.py` to set `REVERT_TEST_BASE`
from the event, and revert-test fails under GitHub Actions without it. A release
checks no range: it requires a passing `check.yml` push run on `main` for the
tagged commit, so a tag pushed before that run finishes fails until the release
is rerun. `tests/test_ci_base.py` covers both scripts. When no variant can violate the
property a correct test checks, extend the generator (`scripts/revert-test-funcs.go`
finds statement sites) rather than the test.
`./check.sh` also runs `cli/e2e/` (`go test -tags e2e ./e2e/...` from `cli/`): the
built binary as a subprocess in a throwaway home, with `cli/e2e/stubreviewer` linked
on PATH as `agy`, `claude` and `codex`. Its environment is built from nothing, so a
case reads no operator setting. `revert-test.py` runs no tagged test, so each e2e
test carries `// pins existing behaviour`.
`./check.sh` runs `scripts/check-mod.py`: `claude plugin validate` must list no tool,
`classic.*` or wildcard event for the mod, and `claude plugin test` runs
`hooks/mod/*.test.tsx`; neither starts a session. Without a `claude` that has both
commands it prints a skip line and passes.
`./check-full.sh` adds `scripts/revert-test-verify.py`, which checks that script's
copy, lock and variant generation over fixture repositories, then the slow headless skill-generation
harness that invokes `claude -p`; it is separate from the turn-end gate.

`cd cli && ./build.sh` writes the untracked `bin/` that this checkout's launcher runs;
`steer bin install` then updates `~/.steer/bin/steer` from it; `BIN_DIR` writes elsewhere.
`./check.sh` builds every shipped target into a scratch `BIN_DIR` and runs
`scripts/check-binaries.py` over it: target, `CGO_ENABLED=0`, version stamps, and the
host binary's `--help`. `scripts/third-party-licenses.py` then requires the tracked
`THIRD_PARTY_LICENSES` to equal the license files of the modules those binaries link;
a dependency change needs its `--write`. The release workflow runs both checkers on
the tagged build before it publishes. `.github/workflows/check.yml` runs `./check.sh` on Linux
and macOS; the release workflow runs that workflow first.

The model-driven tests under `tests/` need PyYAML in `tests/.venv`. Read the
runner's help for options and select the model explicitly. Focused generation:
`tests/.venv/bin/python3 tests/skill_test.py --test <name> --model <model>`;
the full serial suite uses `tests/run_tests.py --model <model>` with that Python.

A run that starts a real agent (`claude -p`, `codex exec`) goes through
`tests/sandbox.py`: under the operator's home the installed guards block for real
and write firings into the live audit log. The runners use it; a manual run is
`python3 tests/sandbox.py [--codex] [--copilot] -- <command>`. Claude Code needs
`CLAUDE_CODE_OAUTH_TOKEN` or `ANTHROPIC_API_KEY` exported, because the sandbox home
holds no login. A run fails if it changed a real Steer or harness file or wrote a
firing to the real audit log or a review to the real ledger; nothing is restored.

For live reviewer verification, `tests/live_reviewers.py` requires an explicit
provider, model, effort and new output directory; see `tests/live-reviewers/README.md`.
It captures real CLI invocations through a registered native gate in the sandbox.
`tests/test_release_tools.py` checks this runner with fake replies in `check.sh`.

To compare reviewer arms on recorded chains, `tests/replay_reviewers.py` stages each
round's saved diff on its `base_sha` and runs `cli/tools/replay-review` (the gate's
own context, prompt and panel; no ledger write) in the sandbox. Keep its rounds,
markers and outputs outside the repository: they quote the reviewed code.

To compare author-side wording (`deny.md`, `cap.md`) on a recorded round 1,
`tests/repair_rulings.py` stages its diff in the sandbox and asks the author model,
with read-only tools, for one ruling per concern under a given deny text. It edits
and commits nothing. Its starts and outputs quote the session: keep them outside the repository.

After a change to how the runtime renders a block, `tests/block_delivery.py` runs a
real agent per harness against a probe guard and requires the guard's reason and
footer in the agent's recorded tool result. A unit test sees only the master's JSON,
not what a harness passes to the model.
`tests/copilot_gates.py` does the same for Copilot CLI with the Stop check runner
and the commit gate armed at project scope (Claude Code's registration), at Copilot's
global scope (`~/.copilot/hooks/`), and at both, where it requires one gate ruling per commit
attempt and one check.sh run per Stop; the gate is reviewed by the e2e stub reviewer.

After a release, `python3 tests/fresh_install.py` builds `tests/docker/Dockerfile`
and runs the README's `## Install` commands per harness on a fresh Linux host, then
the copy's `bin install`; every version must equal the manifest's. It reads the
commands from the README, so a change to that section changes the test.
`--snapshot <tag>` keeps each installed container as a local image, and the next
release's `--update-from <tag>` runs the README's `## Update` commands in it. It needs Docker and the network and stays outside `check.sh`.
`--local` installs this checkout's HEAD with a Linux build instead, so it runs before a
release; `--uninstall readme|plugin-first|steer-first` then arms the global gate, check runner and
status line and removes them through the README's `## Uninstall` lines, after removing
the plugin, or before removing it, which is the only test of what `claude plugin uninstall`,
`codex plugin remove`, `pi remove` and `copilot plugin uninstall` write. Guard and rules removal is covered in `cli/e2e/` alone.
Pi takes no `file://` source, so a `--local` Pi run serves the staged checkout from a
`git daemon` in the container; Copilot CLI loads a `--local` copy in place from the
staged checkout and disables rather than removes it. `--readme <file>` reads the commands from another file,
which tries a harness's block before the README carries it.

For routing changes, `tests/routing_scenarios.py --model <model>` runs the
`/steer --headless --route-only` scenarios in
`tests/test_data/routing.yaml`.

For report prose changes, `tests/report_scenarios.py` copies the working-tree
skill into saved scenarios and writes output under `tests/scenarios/out/`.
Read `tests/scenarios/README.md` for the human assessment checklist; the runner
has no mechanical pass/fail oracle for comprehension.

## Operational locations

- Operator settings: `~/.steer/config.json`; use `steer config show` to see values
  and their source. `cli/internal/settings/` owns the shared settings metadata.
- Machine name: `~/.steer/host` (`gate.HostID`); `steer host` reads it and
  `--former` declares a name this machine used before.
- Evidence: `~/.steer/state/<component>/`, resolved through `statestore` with
  legacy-path fallback. Ledgers, snapshots and logs are machine-local and partial.
- Guard/rule stores: `.steer/hooks` and `~/.steer/hooks`, resolved through
  `hookstore`. Project scope anchors at the repository root, as do project harness
  configs and instruction documents (`steerpath.ProjectConfigDir`); a new project
  path resolver goes through it. The filesystem
  path, the registration string and the repository-relative path are three
  different forms; see [harnesses and storage](ARCHITECTURE.md#harnesses-and-storage)
  before changing one. A new write into a store goes through `hookstore.WriteFile`,
  which refuses a symlink the repository may carry. Read the registered master
  when diagnosing execution or audit data.
- Stable hook executable: `~/.steer/bin/steer`; `steer bin install` updates it and
  repairs Steer-owned registrations. Reviewer timeout changes need channel
  re-registration to update the harness timeout too.

## Steer Rules
<!-- managed-by-steer -->
- never add a Go test that nearly copies another test in the same file | add the case as a row in the twin test or a shared helper; if the test is distinct, say what it checks in its doc comment and retry
- never commit on main or push to main in this repository | work on a branch and merge through a pull request
- never change the repository-root README.md | the maintainer edits README.md by hand; tell the user what change it needs and quote the text
- When you add another variant of an adapter, stream, store, bridge, runner or command (a harness, a reviewer, a JSONL stream, a test runner, a subcommand), move the code it shares with the existing variants into one helper, and keep in each variant only what differs. Do not copy an existing variant's body. A copy that a test requires to stay identical is exempt.
<!-- end-managed-by-steer -->
