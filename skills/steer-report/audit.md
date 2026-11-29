# Steer Report — the audit of installed fixes

Step 1 of `SKILL.md` sends you here. Finish this audit, then go back to Step 2.

## Read the fields, report the facts

Each record's score row carries an `observation` with seven blocks; join it to the
status summary row by exact `id`. Read those; say what they
show, in the vocabulary `SKILL.md` sets under "Words the reader sees".

| Block | What it holds | What you may say from it |
|---|---|---|
| `counts` | `split_ts`, `observed_ts`, `unit`, and per window `{hits, eligible, first_activity_ts, last_activity_ts}` | The two windows' sizes and dates. Never a rate comparison. |
| `recurrence` | `occurred`, `matches`, `example_kind`, `example`, `example_ts` | Whether the record matched again, and the newest example. Never that the problem came back: read the example first. |
| `firing` | `applicable`, `log_present`, `hook_id`, `scope`, `class_scoped`, `rows`, `units` | What the guard's audit stream recorded, and over what. |
| `fixtures` | `applicable`, `state`, `cases`, `changed`, `verified_at`, `shadowed`, `reason` | Whether the guard's stored cases were last run against the guard installed now. Never that the guard blocks correctly in the field. |
| `checks` | `applicable`, `attribution`, `stream_present`, `registered_host`, `other_host`, `check_id`, `scope`, `executions`, `outcomes`, `blocked`, `changed_detector` | What a repository check's executions on this machine recorded, and over what. |
| `review` | `applicable`, `rule_key`, `chains`, `reviewed_rounds`, `finding_rounds`, `finding_chains`, `findings`, `newest_ts`, `matched` | What the reviewer did with a reviewed rule after its install: how often it read the rule and how often it named it in a finding. Never that a finding was correct, and never a recurrence. |
| `coverage` | the two coverage maps plus `zero_eligible_after` | Which units the window could not account for. |
| `provenance` | `kind` plus the identities per window | Whether the reviewer setup, or the way Steer reads session history, changed between the two periods. |

There are three readings and no fourth:

- **The record matched again.** `recurrence.occurred` is true. **Act on this first.** Open `recurrence.example` and decide whether the record still describes the problem. `example_kind` says what the example is: `adjudicated_finding` is a reviewer's confirmed concern; `cluster_key` is the text a classifier grouped a session's friction by, and is NOT a confirmed escaped failure. **An example that does not belong to the recorded problem is a false match, and it establishes no recurrence.** The record's own regex is then the defect, and the installed fix is not: read the other matched findings with `steer fix match` under the record's `--corpus`, scope flags and `--installed-ts`, tighten the regex until it excludes the unrelated ones and still holds the known members, then `steer fix register --supersedes <id>` with the same corpus, binding and scope. Keep which counts hold unrelated matches for a request, and correct a count only for a window whose matches you read completely — a false match in one window establishes nothing about the other. The replacement record opens a fresh window at registration, so its baseline is not the old baseline minus the false matches. The proposal says in one clause that tracking restarts; the window arithmetic and dates wait for a request. On a `branch-findings` record a match is a recurrence only when its defect was committed after the install. A branch review reads every commit of its branch, so a review run after the install re-reads the commits made before it, and the score places the review in the after-window by its start time alone. For each matched after-window review (`recurrence.example_ts`, and the `ts=` lines `steer fix match` prints under the record's flags and `--installed-ts`), find its row in `~/.steer/state/branch-review/reviews.<host>.jsonl` by `ts` and `repo`, and list the branch's commits that touched the finding's file (every commit, for a finding that names none): `git -C <repo> log --format='%H %aI' <base_sha>..<head_sha> -- <file>`. Read the author date, since a rebase moves the committer date. When every listed commit is older than `counts.split_ts`, the review re-read a defect made before the install: it is no recurrence and no evidence about the fix, so rework nothing for it. When a later commit is listed, read its diff (`git show <sha> -- <file>`); the match is a recurrence when that commit made the defect. A finding on one of the row's `dirty_paths` was uncommitted work at review time, after the install. When the repository or those commits cannot be read here, the timing is unknown: say so, and rework nothing for that match. A review prompt entry (`tier: review`) skips this test: it acts when the reviewer reads the branch, so a hit in a review run after the install is a review the entry was in, and reads as a recurrence. On a reviewed rule's record the test applies to the `deferred` group alone. A recurrence beside `firing.rows: 0` on a known log points at the rule, its coverage or its registration — the guard recorded no block over work the class did match. For a repository check, `checks` separates three cases: zero `executions` on a known stream means the check never ran here — look at the adoption and the `check.sh` wiring; executions that all passed mean the check ran and did not catch the problem — look at the detector; `blocked` above zero means it stopped turns and the problem still came back — look at whether the class is wider than the check. `changed_detector` above zero means some of those runs carried a detector digest other than the registered one, moved by an edit, a new digest format or a rebinding of the id: they are runs of the same check id, already in the counts, and the record keeps following it. A moved digest never calls for a new record; only `artifact.state: changed` does, where the id now names another check and some of those runs can be its. On a record with `declined: true`, nothing was installed: the recurrence is a reason to reconsider the refusal, never a fix that failed. A reviewed rule's record (`tier: reviewed`) on the `review-findings` or `branch-findings` corpus is its own case: the rule makes the reviewer raise its class more often, so `counts` rise with the rule's catches and do not read the agent's compliance. `review.matched` puts each matched chain in one group, and the groups sum to `recurrence.matches`. Act on each group that is above zero: `named` chains held a finding that named the rule — the rule caught something in them, though the ledger does not tie that finding to the match — so say the rule is working and leave it in place; never rework its text for its own catches. `unnamed` chains gave the reviewer the rule, and it caught the class without naming it — the defect still did not land, so leave the rule in place. On a `branch-findings` record a caught defect can already be in the branch's commits, since branch review blocks nothing: `named` and `unnamed` there mean the reviewer raised it, not that it never reached a commit, and an accepted catch the author left unfixed is `deferred`. `unreached` chains had no reviewed round that gave the reviewer the rule, whether or not their defect landed: their commits changed no file on the review paths the gate read, the gate could not read the rule, or a gate older than reviewed rules reviewed them. Compare `unreached_paths` with the rule's `rules[].review` paths from the status snapshot, and propose wider paths only for the files that fall outside them; the record froze the old paths, so the change needs a superseding record. `deferred` chains gave the reviewer the rule and hold a matched finding the author accepted and did not fix (`[ACCEPTED, not fixed]` in `steer fix match`): the defect landed, so read them as a recurrence under any other fix. `elsewhere` chains did not record a project rule's repository, so the rule could not reach them, whatever their verdicts: they say the record's scope is wider than the rule, and propose a narrower scope. Propose a check or guard only when the caught findings share one mechanical tell, and step the reviewed rule down with `--no-review` only when the new fix covers everything the rule checks. On `transcript-friction`, a reviewed rule's recurrence is the problem reaching the user again, read as for any other fix.
- **The accounting is incomplete.** `firing.applicable` is true while `log_present` is false, or a bound `checks` block reads `stream_present: false` with `other_host: false`. A block with `other_host: true` is not this case: name `registered_host` as the machine that holds the check runs. **Act on this:** name the cause. An absent guard audit log and a repository with no check evidence on this machine have no command; name the cause rather than handing the user a command that changes nothing. A coverage map's `unknown` units do not put a record in this reading: they are left out of the counts, which stand over the rest, and no command recovers them. Keep how many were left out and why for the explanation; surface the gap when it limits the assessment. `unknown_scope` is a review sequence that recorded no repository or changed files; the `unknown` remainder beyond `unknown_scope` + `unknown_evidence` is a session that recorded no project; `unknown_evidence` is `pending` + `ledger_missed` + `ledger_overdue`. `ledger_missed` is a ledger the resolver searched for and did not find; nothing routine recovers it. `ledger_overdue` is a ledger the resolver has not read yet; the status entry for `unresolved_rows` owns that repair on this machine, and a row on another host's shard is read there. A `null` `scope` is its own case: the record has no frozen eligibility rule, so its two windows count different opportunity sets. Scope it with `steer fix scope <id>`, which restarts its after-window.
- **The window is quiet.** Eligible work arrived and the class did not. Say that, and stop there. `zero_eligible_after` is the separate case: no eligible work has arrived at all, which is not a quiet window and is not a fault — every freshly installed record reads that way.

Use these readings to form the executive assessment in Step 5 of `SKILL.md`.
Give the recommendation and its concrete reason. Keep the underlying counts,
dates, excluded units and examples for a requested explanation, unless a fact
changes the decision. Group records needing no action. A short assessment must
still distinguish absent opportunity, absent evidence and no observed recurrence.

> The tracked problem has not appeared again in subsequent work. Leave this fix
> in place; that observation alone does not establish how much it helped.

Read `provenance` before you weigh the two windows against each other. When the `before` and `after` lists differ, two instruments counted them — a different reviewer, or a different transcript parser — and the counts describe two measurements rather than one. One difference is undecided rather than a second instrument: a bare reviewer string on one side and the same string followed by `(provider <name>)` on the other means the older rows did not record a provider, so the pair cannot tell whether the provider changed. Equal lists do not prove the reverse: a session keeps the signals of a transcript file its latest read did not reach, counted by the instrument of that earlier read.

For every record with a recurrence you confirmed by reading its matches, open the target file and decide between:

- **Rework** — the fix was aimed at the wrong tell. Fix it, then `register --supersedes <id>` so the old record is retired with a forward pointer and the new one gets a fresh baseline.
- **Remove** — the class is not mechanizable after all, or the defect stopped mattering. Remove the fix with its tier's remove command and a `--reason` (`steer check remove`, `steer remove`, `steer rules remove`, `steer commit-gate addendum remove`), then `retire <id> --reason "..."`. Each remove command archives the fix first; `steer archive list` shows the entries, and `steer archive restore <id>` puts one back through its tier's installer. A restore refuses an id its tier holds now, and a check comes back only when its cases still validate.

A gate that never fires is not free. It costs oracle runtime on every commit and, worse, it reads as coverage that does not exist.

## Read the stored cases of a guard no record names

A guard needs no record. A record names a defined problem and tracks it against a
baseline, and a guard installed as a preference has no "before" to compare. A
`hooks[]` row is such a guard when no `interventions[]` row carries its `name` as
`hook_id` with its `scope` as `artifact.scope`. Every installed guard-tier record
has an `artifact`; a null one is a declined record, which installed nothing and
names no guard. The guard row's `fixtures` has the shape and states of a score
row's `fixtures` (the field reference below), and it is the guard's whole audit
here. Say what the state shows, then that no comparison is kept:

> Stored cases: 14 passing against the guard as installed now. No before/after
> tracking is available for it here.

- `current` gives `cases`, and `shadowed` when above zero: those cases another
  guard stopped first, which this guard's pass did not establish.
- `stale` names each `changed` component and the rerun:
  `steer test <name> --scope <scope>`.
- `none` says no stored pass is kept for the current guard. Never say the guard
  failed.
- `unavailable` gives its `reason`.

Group the guards whose cases pass into one line. Never call a guard "untracked",
and never say how or why it was installed beyond what its `source` shows. Do not
offer to register a record for a guard on its stored cases alone: a record names a
defined problem, and stored cases are no evidence of one.

## Read feedback from blocked agents

A guard block's message offers the blocked agent `steer contest FIRING_ID "reason"`,
and a check.sh Stop block's message offers `steer contest --run RUN_ID "reason"`. The
agent holds the task context at the moment of the block, so its contest is the
cheapest signal that a block was wrong for the task. It is still a complaint, not a
judgment: it reads no rule and no evidence beyond its own task.

```bash
<STEER_BIN> audit contests --json
```

This reads no case evidence and spends nothing from the reading pass below. For
each guard in `guards[]`, inspect these facts. Present relevant feedback using
the plain wording in Step 5; routine totals stay in the supporting evidence:

- `contested` distinct firings, with each firing's `reasons[].reason` read in the
  agent's own words. Several contests of one firing are one contested firing.
- `unread` as its own number. A contested firing that no receipt names is in both
  counts; never add them, and never call an uncontested firing agreed.
- `not_offered`: blocks whose message carried no contest line, from an older master
  or a failed identifier allocation. Silence from these agents is not agreement, so
  retain how many of `firings` offered no feedback path; disclose this when it limits a claim about feedback.
- A firing whose `applies` is not `current` was recorded by an implementation
  other than the installed one. Its contest describes that older guard.
- `judgment` is the latest receipt's judgment, when one exists. A contested firing
  judged `prevented` is a disagreement between the agent and a reader; show both.

Keep `contested_excluded` and `unmatched[]` apart from the counts in the evidence. An unmatched
contest names a firing no guard store on this machine holds: the row may sit on
another machine, or the master may have failed to log it.

`checks[]` holds the same account per repository for check.sh Stop blocks:
`blocks`, `contested`, `unread`, `not_offered` (blocks whose reason carried no
contest line) and `contested_excluded`, with each contested block's
`reasons[]` and, when a receipt reads it, the latest reading of each of its
`failures[]`. `unmatched_checks[]` names contested runs no recorded block here
carries. Read and summarize them by the same rules as a guard's.

```bash
<STEER_BIN> sleep list --json
```

Each `sleep` row is the user letting one guard (`kind: guard`, `target` its name),
or one repository's check.sh (`kind: check`, `target` the repository), through in
one `session` from `started_ms` to `until_ms`; a `wake` row ended one early. A
sleep is the user's own signal that a block was unwanted at that moment. Report it
beside that guard's or repository's contests, never as a judgment that a block was
wrong.

A contest never unblocks anything and never exempts a guard, and never recommend
removal on contests alone. The reading pass below reads contested blocks in queue
order, among the flagged cases the queue lists ahead of the rest, so its case cap
can leave some unread. When contested blocks remain unread after the pass,
offer the user a deeper audit of them: read each one with
`steer audit show ID --max-bytes 8000` and record a judgment by the rules of
`./reading.md`. A case `show` refused at that allowance needs the size its refusal
named. Read none beyond the pass unasked.

## Read a sample of the recorded blocks

The counts above say whether a problem is still happening. They never say whether a
guard blocked the right thing, or whether check.sh stopped a turn for a real failure
of that turn's work. That is settled one case at a time, by reading the block in its
original task context, and separately what the task did next. `steer audit` is that
path, for guard firings and check.sh Stop blocks alike.

A pass reads at most 12 cases through a reader subagent, or 3 when you read them
yourself, and each case at most 8,000 bytes. `./reading.md` holds the pass: the
queue, how each case is shown and recorded, and how the commands enforce both
bounds. Guard firings and check blocks share one pass.

### Start the reader

When your harness lets you start a subagent, start one reader per report and give it
the brief below. Start it on the model you are running on now; where the harness lets
you name a subagent's model, name that model explicitly. Continue with the rest of
this audit while it reads, and take its account before Step 5 of `SKILL.md`.

Replace `<SKILL_DIR>` in the brief with this skill's absolute directory, and
`<STEER_BIN>` with the launcher Step 1 of `SKILL.md` resolved:

> Read `<SKILL_DIR>/reading.md` and run one reading pass of recorded Steer blocks as
> its reader `subagent`, with a case cap of 12. The launcher is `<STEER_BIN>`: write
> that path wherever a command shows the launcher placeholder, and run each command
> as it stands. Record a receipt for each case you read; exclude nothing, repair
> nothing and edit no file. Your final message is the account that file's last
> section describes, and nothing else.

When your harness offers no subagent, read the cases yourself: Read `./reading.md`
and follow it as reader `inline`, with a case cap of 3.

### Use what comes back

The account holds the queue's counts and coverage, one line per clean reading, and
every other case in full.

- A guard judged `incorrect` goes to "Repairing a guard you judged incorrect" below,
  and a check block's readings to "Where a check reading's repair goes".
- A case `show` refused, or a listed case left unread, is unread work. Never treat
  retrieving a case as having inspected it. When the user asks to read a refused
  case, pass `show` the size its refusal named.
- A case that records no real work: tell the user what shows it is a test, and offer
  `steer audit exclude ID --reason "..." --evidence PATH`. The record stays where it
  is; the queue and every count leave it out. Exclude nothing unasked.
- An over-fire or a derailed task: say so as an explicit finding and offer the user a
  focused drill-down or a reading of every recorded case for that guard. Full
  inspection is always the user's option; it is not the default, because reading
  cost grows with the installed inventory.

Do not show a returned case again unasked. To explain a reading on request, show
that case again with no `--max-bytes`: its receipt is among the case's prior
readings, which an allowance withholds first.

### Where a check reading's repair goes

Each reading points at one destination. Say which, and hand the user the next step
rather than taking it unasked.

1. **Production fix.** `valid`, `introduced`, and the continuation did not fix it
   (`routed-around`, `declined`, `interrupted`). The defect the turn introduced is
   still in the code. Name it and where it is. Nothing in Steer changes.
2. **Detector repair.** `invalid`. The check is wrong, and a check that blocks real
   work for no defect teaches agents to route around it. Repair the detector through
   its lifecycle: edit the script or test, add the blocked case to its cases, and
   `steer check test ID` before anything is declared again (`steer check guide`
   is the authoring contract). Never loosen a detector to hide a `valid` failure.
3. **Oracle wiring repair.** An `integration` failure, or an `oracle` failure from a
   step of check.sh itself. The fix is in check.sh: add the managed line for an
   unreported check (see `steer check guide`), or repair or move the failing step.
4. **Failure outside the task.** `valid` and `pre-existing`. The defect is real and
   the turn did not cause it; the block cost that turn its end. Say that, name the
   defect, and leave the choice to the user: fix it on its own, or decide whether
   this check should stop turns that did not touch what it reads.

**Receipts are preserved through repairs.** A receipt records the detector that ran,
so after a detector repair its failures read `historic`; that is correct, not stale.
Never re-record a reading to make it current, and never exclude a real block because
its detector was wrong. A repaired detector earns trust from its own cases, then
from new blocks read under it.

### Repairing a guard you judged incorrect

A block judged `incorrect` is this pass's highest-value output, and it needs a
destination. Enter these steps only after `steer audit record --judgment incorrect`
holds the judgment; that record is the evidence the repair answers to.

1. **Read what fired.** Take the firing's scope, the guard identity it names and
   the action it blocked. The reader's account carries them; the store its
   `unit` names gives the scope. The identity
   matters: a guard rebuilt since the firing is not the code that blocked it.
2. **Choose the remedy before editing anything.** An incorrect block does not
   always mean a new guard version. Four remedies are distinct: the store file
   already allows this and only the runner carries the old source (publish it);
   the guard's own logic is too broad (rework it); the rule the guard enforces is
   wrong (revise the rule, then the guard); or the class is not guard-shaped at
   all (remove the guard and say what replaces it). `steer status --json` answers
   the first one: `posture.masters[].sources`.
3. **Reproduce before you change the guard.** Store the blocked payload as an
   `expect: allow` case with the filesystem context it needs, and keep every case
   the guard already holds. Run `steer test <guard>` and confirm the new case
   fails. A payload that already passes standalone has not reproduced the firing:
   the runner normalizes one tool call into several, so the shape the guard saw
   may not be the shape the harness sent. **Never invoke the installed master to
   reproduce or check a firing.** It appends synthetic rows to the live audit
   stream, beside the master's own file, and the unjudged count stops being a
   measure of real work. `steer test` runs byte-identical copies in a temporary
   store for exactly this reason. If a probe the fixture runner cannot express is
   unavoidable, copy the master into a fresh temporary directory, invoke that copy,
   and keep its rows and evidence sidecars out of the live store.
4. **Repair, rebuild, then read the rebuild.** After the edit run
   `steer hooks rebuild --scope <scope>`. It publishes and registers the runner
   and reruns the stored cases, but it reports a fixture failure without failing,
   so read its `fixtures:` lines rather than its exit status. Then check that the
   harnesses you care about register that build: `steer status --json` again.
5. **Supersede the fix record, keep the audit receipt.** The record binds the fix
   and changes with it. The receipt describes the implementation that actually
   fired and stays true; it is why the repair exists.

Say which remedy you chose and what the rebuild's fixture lines reported. A guard
that passes its cases has established what it intercepts under this build, and
nothing about what it will do in the field.

**Keep the assessment bounded by what was read.** Use the account's `counts` and
`coverage` to distinguish inspected cases, cases still unread, and older implementations.
Keep exact queue totals and case sizes in the supporting evidence. Mention
remaining inspection when it limits a recommendation or needs a user decision.
A successful sample must never sound like approval of every recorded block.

> The two blocks I inspected stopped real mistakes. Other recorded blocks still
> await inspection; I found no reason in these two cases to change the guard.

For a check block, preserve whether the failure was real and whether it belonged
to the task, using plain language:

> The check found a real test failure that was already there before the task
> began. The task ended without repairing it.

Three limits hold on every sentence you write from this pass. **An inspected
fraction is never an efficacy estimate**, so no percentage and no direction follows
from these judgments. **Reading a sample certifies nothing about the rest.** And
**new unread work never erases a prior finding** — say "previously read blocks were
correct; nine new cases await reading", not "audit pending".

## The `interventions[]` rows of `steer status --json`, and their score rows

A live record has two rows, joined by exact `id`. The status snapshot's
`interventions[]` is the **full** inventory, one summary row per live class: `id`,
`class`, `problem`, `intervention`, `tier`, `target`, `status` (`active` or
`rejected`), `hook_id`, `scope`, `artifact`, `corpus`, `unit`, `signal_kind`,
`recurred` (`observation.recurrence.occurred`) and `before` / `after` incidence
(`hits`, `units`, `rate`). The `steer fix score --json` row with the same `id`
carries the detail: `scope`, `before` / `after` (`hits`, `chains`, `rate`, where
`chains` is the unit count whatever the corpus), `before_coverage` /
`after_coverage`, `observation`, and for a refused class `reason` and `reopen`.
The regex that defines a class, `match`, is on the queue's row for each record the
queue lists. `problem` and `intervention` are the record's own explanation, authored when the
evidence was in hand: what goes wrong, and what this record does about it. Lead
with them — a `class` is a label and a `match` is a regex, and neither says what
the class is. On a `rejected` row the `intervention` is the one that was
considered, or the sentence `no suitable fix was identified` (`no suitable
intervention was identified` on an older record; tell the reader no fix was found).
This is the dedup source — a class here is decided. `corpus` and `unit` name the
evidence the class is counted over and what one denominator entry is:
`review-findings` counts by `chain`, `branch-findings` by `branch` (one branch
review each), `transcript-friction` by `session`. Never compare two corpora's
rates. A session-unit row also carries
`signal_kind` — the classifier kind its regex was authored against (`any`,
`user_corrections`, `user_rejections`, `tool_failures` or `hook_blocks`). Each row also carries
its measurement conditions:
- `scope` — the frozen eligibility rule: `{version, all}`, or `{version, repo,
  path}` at version 1, plus a `harness` id list at version 2, plus `repo_root`
  (one exact repository root) at version 3. The predicates
  combine with AND. `null` is a legacy record: its two windows describe
  different opportunity sets, and no scope is ever inferred for it. Run
  `steer fix scope <id>`.
- `before_coverage` / `after_coverage` (score row) — each window's unit accounting:
  `total`, `eligible` (the denominator), `ineligible`, `unknown`,
  `unknown_scope`, `unknown_evidence`, `pending`, `ledger_missed`,
  `ledger_overdue`, `partial_exposure`. An unknown unit is not counted; it
  never shrinks the denominator. `unknown_evidence` is `pending` +
  `ledger_missed` + `ledger_overdue` on a map written by this version.
  `partial_exposure` is the session corpus's own category, for a session that
  straddled the install and so ran under both regimes: `unknown` means the
  scope could not decide, `partial_exposure` means the window could not.
- `observation` (score row) — what the corpus recorded. Seven blocks:
  - `counts` — `split_ts` (the boundary: the install, the refusal, or the
    scope migration), `observed_ts` (the read's clock), `unit`, and `before` /
    `after`, each `{hits, eligible, first_activity_ts, last_activity_ts}`. The
    two timestamp pairs are different things: the period bounds express an
    empty window and say how long one has been quiet, and the activity bounds
    name the eligible work actually seen, which an empty window cannot express.
    On a `branch-findings` record (`unit: branch`) both windows count branch
    reviews, never commit chains, and a commit-chain record's windows count no
    branch review.
  - `recurrence` — `{occurred, matches, example_kind, example, example_ts}`.
    `example_kind` is `adjudicated_finding` (a reviewer's confirmed concern) or
    `cluster_key` (the text a classifier grouped a session's friction by, which
    is NOT a confirmed escaped failure). Read the example before acting.
  - `firing` — the guard audit stream: `{applicable, log_present, hook_id,
    scope, class_scoped, rows, units, newest_ts}`. `applicable` is false for a
    tier that writes no audit rows and for a record naming no hook.
    `log_present: false` is unknown activity, never a known zero. `scope` is
    `eligible_units` (rows joined to this class's own eligible units, and
    `class_scoped` is then true) or `window_period` (every row this hook wrote
    inside the window's bounds, whatever work it landed on). A `window_period`
    count cannot establish that the guard fired on this class's work.
  - `fixtures` — the guard's stored cases, read against the guard as it is
    installed now: `{applicable, state, cases, changed, verified_at, shadowed,
    reason}`. `state` is `current` (a retained pass whose fixtures, guard, rule
    and master all still match), `stale` (a retained pass that no longer
    matches, or whose components could not all be read — `changed` names them
    and `reason` explains a read failure), `none` (the guard was resolved and
    holds no retained pass; a verification that failed and one that a rebuild
    invalidated leave the same manifest state, so this makes no historical
    claim), or `unavailable` (this reading could not attribute or reach the
    store — `reason` says which). A project-scope record is attributed only to
    the checkout it was registered against, and a record frozen on another host
    reads `unavailable` here. `cases` and `shadowed` describe a retained pass
    and are absent without one; `shadowed` counts cases another guard
    intercepted first, which that pass did not establish this guard blocked.
    A pass is over inputs frozen at verification time: `current` says the
    stored cases passed under this exact guard, rule and master, and says
    nothing about the guard being reached in the field. Never read it as
    efficacy, and never read `none` as a failed guard.
  - `checks` — a check-tier fix's execution stream: `{applicable, attribution,
    stream_present, registered_host, other_host, check_id, repo, scope, class_scoped, executions, outcomes,
    blocked, changed_detector, units, newest_ts}`. It counts executions recorded
    on THIS machine only; review history can hold another machine's commits, so
    a zero there can be work this machine never ran. `attribution` is
    `unavailable` for a record that binds no check. `stream_present: false` is
    unknown activity, never a known zero. `registered_host` is the host that
    registered the fix; with `other_host: true` and no stream here, its runs are
    on that host, and this machine has no coverage gap to repair. `scope` follows `firing`: a review
    record counts every execution in the window's bounds (`window_period`), a
    session record counts Stop runs in its eligible sessions (`eligible_units`).
    `outcomes` counts by execution outcome, `blocked` counts failures whose run
    blocked a turn, and `changed_detector` counts runs whose detector digest
    differs from the registered one — the same check id, counted like the rest.
  - `review` — a reviewed rule's after-window activity, read from the ledger rows
    of the window's eligible review chains: `{applicable, rule_key, chains,
    reviewed_rounds, finding_rounds, finding_chains, findings, newest_ts, matched}`.
    `rule_key` is `<scope>:<id>`; a project rule counts only the chains of the
    repository it was registered in, and `unplaced: true` marks a project record
    that names none, which counts nothing. `reviewed_rounds` counts the rounds a
    reviewer answered with the rule in its prompt; `finding_rounds` and `finding_chains` count the
    rounds and chains with a finding naming it; `findings` counts those findings
    by severity, and a NITPICK did not block. A finding naming the rule is a catch,
    so on a reviewed record read the agent's compliance from `counts` and
    `recurrence` over sessions, and the rule's precision from how the author
    answered its findings in those chains. On the review-findings and
    branch-findings corpora a catch
    that the record's regex and verdict filter admit also matches the class, so
    `counts` and `recurrence` there can rise with the rule's catches. `chains: 0` is absent opportunity. `reviewed_rounds: 0`
    beside eligible chains means no round in them recorded the rule as applied:
    no commit changed its paths, or the rows came from a binary that did not
    record the field. A chain whose adjudication is pending is not eligible, so
    its catches wait for the resolver.
    A branch-findings record reads the rows of its window's branch reviews, one
    chain each. `matched` is present on a review-findings or branch-findings record only: `{elsewhere, unreached,
    unreached_paths, deferred, named, unnamed}`, one group for each
    after-window chain the class regex matched, taken in this order of precedence:
    `elsewhere`, then `unreached`, `deferred`, `named` and `unnamed`. A record
    with `unplaced: true` carries no `matched`: propose to supersede it with the
    same binding, so the new record freezes the rule's repository.
    `unreached_paths` lists every changed path of the unreached chains.
  - `coverage` — `before` / `after`, the same maps as above, plus
    `zero_eligible_after`. That flag is a statement, not a fault: every freshly
    installed record has zero eligible after-units, and absent opportunity is
    not an observed quiet window.
  - `provenance` — `{kind, before, after}`. `kind` is `reviewer` (the reviewer
    identities that counted a chain window) or `parser` (the parser-and-adapter
    identities that produced a session window). A reviewer identity is the row's
    instrument string, followed by `(provider <name>)` when the row recorded one;
    a row without the provider shows the string alone, and its provider is
    unknown. Labels only: no rule here
    compares them. A window whose two lists differ was counted by two
    instruments, which is a reason to read the examples rather than the counts.
  - `declined` — true on a refused record. Its after-window is the period since
    the refusal, so a recurrence there implies no fix that failed.
- `artifact` (summary row) — the fix the record binds and where it stands now:
  `{id, scope, repo, state, detail, removed}`, `null` on a declined record. It is read
  beside the observation and never enters it. `state` is `present` (the entry
  holds the text the record froze; on a check, `detail` notes a detector digest
  other than the registered one, which the record follows), `changed` (the same id
  with other text, or a check id declared with another binding kind or target;
  `detail` names both, and its window can mix runs of the two checks),
  `absent` (a readable store no longer holds
  it, or a check is still declared with the retired `go-test` binding, which
  `detail` names), `unreadable` (`detail` names why), `unbound` (a legacy record that names
  no entry), `elsewhere` (a project entry or a check in a repository other than
  the one read) or `unplaced` (a project entry whose record names no
  repository). A review entry is read where the commit gate reads it: the
  global store on disk, the project store at HEAD. **An `absent` fix is not a
  quiet window:** the record measures a fix that is no longer there, so
  put it back with `steer archive restore <id>`, which reinstalls it from the
  store's archive, or retire the record. A retired `go-test` check is still in
  the manifest and the restore refuses it: run the replacement `detail` names. `removed` is set on a `present` or
  `changed` fix whose store archived a removal of it after the record's split
  (compared in whole seconds): the fix is back, and the window may span a
  period without it. The archive proves a removal was written, not how long the
  fix was gone, so read the record's window against that time before trusting
  its counts; a fresh `steer fix register --supersedes` starts a clean window.
