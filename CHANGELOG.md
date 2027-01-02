# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

- **`/steer-report` finds older cases of a mistake without reading more as the
  history grows**: `steer fix findings --undecided` lists, under each new
  finding, the 10 read findings that share the most words with it, and
  `steer fix search "<words>"` lists the 30 closest to a description. They
  replace a regex search whose matches grew with the history.
- **`/steer-report` no longer reads the whole review dump when no finding is
  new**: ask for a full sweep to get one.

## [0.9.0] - 2026-12-29

### GitHub Copilot CLI

- **Steer runs in GitHub Copilot CLI**: install the plugin and run
  `/steer-setup` to arm the commit gate, the turn-end `check.sh` runner, guards
  and rules there. `--harness copilot` works on `steer commit-gate install`,
  `steer check install`, `steer hooks sync` and the guard and rule commands.
  Like Pi, Copilot is optional: status names it only where it is installed or
  armed.
- **Global scope uses files of its own**: Steer writes
  `steer-commit-gate.json`, `steer-checks.json` and `steer-guards.json` in
  `~/.copilot/hooks/`, and rules in `~/.copilot/copilot-instructions.md`. Start a
  new Copilot session after setup. A hook file you add to becomes yours: Steer
  no longer rewrites or deletes it.
- **Project scope is Claude Code's**: Copilot runs a repository's
  `.claude/settings.json` hooks and reads its `CLAUDE.md`, so
  `--harness copilot --scope project` writes those files. Copilot runs them only
  in a folder you trust. Where they run, Steer's global gate and
  check runner stand aside, so one commit gets one review.
- **Copilot work is recorded as Copilot's**: firings, check runs and reviews
  from a Copilot session read `copilot`, also when a `.claude` hook made them.
  `/steer-report` and `steer report` mine Copilot sessions, subagents included,
  and the firing audit reads them.
- **Not available in Copilot**: the status line, the graphical bands, and review
  outcomes. Steer does not read an agent's rulings back from a Copilot session.

### Reviewers

- **The default reviewer models changed**: with no `reviewer.model` set,
  `claude-code` reviews with `claude-sonnet-5-6` (was `claude-haiku-5-5`) and
  `codex` with `gpt-6.1-terra` (was `gpt-6-luna`), both at low effort. These
  models cost more per review. A model or effort you set is kept.
- **Copilot CLI can review**: `steer config set reviewer.provider copilot` runs
  each review in a private Copilot home with read-only tools, none of your
  hooks, plugins, MCP servers or instructions, and no saved session. Each
  reviewer run counts against your Copilot plan. Branch review refuses
  `copilot`.
- **An `agy` review no longer uses your `agy` settings**: it runs under Steer's
  own permission rules in a private home, with a copy of your login, and adds
  nothing to your `agy` history. A deny-everything `agy` configuration kept for
  Steer is no longer needed. The reviewer can still read files outside the
  repository. Branch review now accepts `agy`.
- **An API reviewer on your own network can use plain `http`**:
  `reviewer.api.base_url` accepts `http` for private, link-local and Tailscale
  addresses and for local host names, as well as loopback. Any other host needs
  `https`.

### When a review blocks

- **A commit is blocked at most 3 times, down from 4**: set another limit with
  `steer config set reviewer.rounds <1-10>`.
- **No review runs after the block limit**: the next commit lands, and Steer
  tells you and the agent that the diff was not reviewed. Earlier versions ran
  one more review that could not block. `steer config set reviewer.final_review
  on` restores it.
- **The reviewer can decide a disputed finding**: with
  `steer config set reviewer.final_say reviewer`, a commit stays blocked until
  each BLOCKING or SUBSTANTIVE finding is fixed or withdrawn, or until the block
  limit. The agent can refuse a finding once, with evidence, through
  `steer commit-gate refuse`, and a reviewer rules on the refusal. That ruling
  sends your prompts from the session to the reviewer. The default stays
  `author`.
- **A wrong code comment no longer blocks a commit on its own**: reviewers rate
  a wrong or stale comment or docstring NITPICK, unless it makes a false safety
  or security claim or breaks a reviewed rule.
- **Reviewers have no limit on the number of findings**: the commit prompt
  stopped at 6 and the branch prompt at 8.
- **Your agent must repair more regressions**: a change that loses, corrupts or
  exposes data, or breaks an operation, documented behavior or a test that
  passed before, is not left because it is rare. The agent may leave a smaller
  regression, and its report then marks it `Regression left:`. It must also
  repair production code rather than change an existing test to satisfy a
  finding.

### Fixes

- **Commits that landed without a review**: a `git commit` behind a dynamic
  option value such as `-c core.hooksPath="$(…)"` is now refused, with a reason.
  A diff, file name, commit message or caller file that is not valid UTF-8 no
  longer makes Codex refuse the prompt.
- **A large diff fits the reviewer's prompt limit**: `agy` cut a long prompt
  without a notice, and Copilot takes its prompt as one argument of limited
  size. Steer now drops whole files from such a diff and names them to the
  reviewer, in commit review and in branch review.
- **`/steer-report` finds more corrections**: a new word list flags about twice
  as many messages as possible corrections, and more of the flags are false.
- **The first `steer report refresh` after the update rebuilds the session
  snapshot**, so that it includes Copilot sessions.

## [0.8.0] - 2026-11-30

### Review before a pull request

- **An opt-in gate holds `gh pr create` until a branch review covers HEAD**:
  with `steer config set branch_reviewer.before_pr on`, or the Reviewer panel in
  `steer dashboard`, Steer installs the built-in guard `steer-before-pr-review`
  in the global store. An agent's `gh pr create` (or `gh pr new`), and in Claude
  Code a GitHub MCP `create_pull_request` call, is denied until `steer review
  covered` reports that HEAD against the pull request's base needs no branch
  review: rulings recorded at HEAD, or a review of HEAD that leaves nothing to
  rule (clean, skipped, or with findings it could not parse). The agent then runs
  `/steer-review` on the base the denial names and makes the pull-request call
  again. A branch with fewer commits since its base than
  `branch_reviewer.before_pr_min_commits` (default 2) opens without a review.
  The gate is off by default.
- **The gate fails open**: it allows the call when the stable executable is
  missing, the query fails or times out, the command does not parse, the
  directory cannot be read, the pull request names another repository or a head
  other than the checked-out branch, or the command passes `--dry-run`.
- **`/steer-setup` offers the gate once** after it arms the commit gate, except
  for a one-project setup and for an `agy` reviewer with no branch reviewer set.
- **`steer status` names a broken gate**: a gate the setting turns on that is
  missing, out of date or not run by an agent, and a gate turned off whose guard
  is still installed, are health issues. Self-protection turned off with its
  guard still installed is now an attention issue while a harness is set up.
- Self-protection reserves the id of every guard Steer ships.

### The `go-test` check kind is retired

- **Every check is a script check**: `steer check init` writes `go test ./...`
  for a root `go.mod`. A manifest that still declares a `go-test` check loads,
  and `steer status`, the dashboard, `steer check list` and the refresh queue
  (`retired-binding`, queue version 20) name it with its replacement. A passing
  `check.sh` still blocks at turn end while such a declaration remains, and
  `steer check exec --all` exits 1.
- **`steer check go-test` is a compatibility shim**: it prints a notice to
  replace the line, fails while the manifest declares a `go-test` check, and
  otherwise runs `go test` with the given arguments.
- Records that the earlier Go executor wrote stay readable but no longer count
  in a run's result or the latest execution.

### Fixes from branch review findings

- **A class found only in branch reviews can be installed or rejected**: when
  one defect recurs across `steer review branch` runs, `steer fix match`,
  `register` and `reject` take `--corpus branch-findings` and count the class
  over branch reviews, one unit per review, where they used to refuse it with
  "regex matches no unit in the scoped baseline". `steer fix score`,
  `steer status --json` and the refresh queue score such a record over branch
  reviews (shown as "branch reviews"), and its frozen evidence entries carry
  `"unit": "branch"`. A machine that runs branch review alone can now graduate
  or dismiss a class. `review-findings` stays commit chains alone, so no
  installed fix's rate changes.
- **Coverage follows the class's corpus**: a registered or rejected
  `branch-findings` class decides branch findings and never a commit finding,
  so `steer fix findings --undecided` and the queue's `undecided_chains` stop
  showing what it decided. `[caught-after=<id>]` now marks only a branch finding
  an active `review-findings` fix matched after its install.
- **Overlap within one branch review needs one finding**: `match` and
  `register` count a branch review as shared with a recorded class only when
  one finding matches both regexes. `register`'s refusal over a rejected class
  stays within its own corpus; `match` also lists `review-findings` decisions
  for a branch candidate.
- **`steer fixture mine --diff` reads a branch review's diff by name**, and its
  candidates' `source.corpus` reads `branch-findings`.
- **`/steer-report` and `/auto-steer`** register a class whose every member is
  a branch review on `branch-findings` instead of holding it as an observation,
  and `/auto-steer` installs it under the same per-tier bars as any other class.

### Other changes

- **A stale check validation is an information issue**: when a check's last
  passing validation no longer covers its detector, cases or executor,
  `steer status` and the dashboard's Diagnostics panel name it with
  `steer check test <id>` as the repair. `status_version` is 42.

## [0.7.0] - 2026-11-28

### Branch review before a pull request

- **`/steer-review` and `steer review` read a whole branch as one change**:
  commit review reads one commit at a time and can miss defects that span
  commits. Run `/steer-review` in Claude Code or Codex (`/skill:steer-review` in
  Pi), or `steer review branch` from the CLI, to review `base..HEAD` together
  with the branch's commit messages, matching reviewed rules, and read-only
  repository access at `HEAD`. Branch review is advisory and blocks nothing.
  Tracked edits that are not committed stop the review unless you pass
  `--allow-dirty`; empty and prose-only branches, and branches that only change
  the content of existing binary files, are skipped unless a reviewed rule
  covers a changed path.
- **Shared adjudication policy and grouped rulings**: your agent tests each
  branch finding under the same adjudication policy (`ACCEPTED`, `ACCEPTED, not
  fixed`, `REJECTED`) that commit review uses, lands accepted fixes as ordinary
  commits through the commit gate, and records the decisions with
  `steer review rule` (`--stdin` or `--clean`). When `branch_reviewer.runs` is
  above `1` and several reviewers report the same defect, one ruling groups
  their finding numbers under `indices` so the receipt and findings dump count
  the defect once. `steer review list` shows each recorded review, its finding
  slots, whether it is rulable, and whether `HEAD` advanced after the review.
  Records live privately under `~/.steer/state/branch-review`.
- **Separate `branch_reviewer.*` settings**: `branch_reviewer.provider`,
  `model`, `effort`, `runs` and `timeout` (along with `BRANCH_REVIEW_*`
  environment variables and `steer review branch` flags) configure the branch
  reviewer in `~/.steer/config.json` and in a new section of the `steer`
  dashboard's Reviewer panel. Unset `provider` and same-provider `model` inherit
  from `reviewer.*`, while branch review defaults to `1` run (up to `5`), a
  `720s` timeout, `high` effort for CLI reviewers (`codex`, `claude-code`,
  `pi`), and higher tool-loop budgets for API reviewers. Switching providers at
  any layer clears a lower layer's model and effort. `agy` is refused for branch
  review, and API reviewers warn when `reviewer.api.tools` is `off`.
  `/steer-setup` introduces `/steer-review` in its closing hand-off.
- **`/steer-report`, `/auto-steer` and `steer fix findings` read branch
  reviews**: `steer fix findings`, the refresh queue (`queue_version` 19) and
  `steer status --json` (`status_version` 41) now include branch reviews
  (`channel=branch`), including on machines with no commit-review ledger.
  Scoring and baselines remain commit-only, so installed fix incidence rates do
  not change. A branch finding matched by an active fix installed before the
  review stays visible inside the fix's scope as `[caught-after=<id>]` so report
  passes can surface post-install catches without reworking the fix; clusters
  consisting only of branch findings are reported as observations rather than
  installed.

### Pause a guard or `check.sh` in a session

- **`steer sleep` and `steer wake` pause one fix for minutes**: when a guard
  block or turn-end `check.sh` block gets in the way of a session,
  `steer sleep guard <name> --session <id>` or
  `steer sleep check --session <id> [--repo <dir>]` lets it pass in that session
  for `1` to `60` minutes (`5` by default, `--minutes`). `steer wake` ends a
  sleep early, and `steer sleep list` shows recorded sleeps and wakes.
- **Slept calls and turns stay audited without counting as blocks**: while a
  guard sleeps, matching calls pass with `enforcement: "slept"` in the audit log
  (not counted as firings or as a `--once` guard's first block) and other guards
  still run. While `check.sh` sleeps, turns end without running `check.sh`,
  recording a `slept` Stop run with the repository's declared checks and keeping
  prior retry state intact. `/steer-report` reads `steer sleep list --json`
  beside contests as a signal that a block was unwanted in that moment, never as
  evidence that the block was wrong.
- **Self-protection and runner checks**: the self-protection guard never sleeps
  and blocks any agent attempt to run `steer sleep` or `steer wake` (except
  `steer sleep list`) or write to `~/.steer/state/sleep`. `steer sleep guard` checks registered runners first
  and refuses if a runner executing that guard predates sleep: run
  `steer hooks rebuild --scope project` in repositories with project guards
  (`steer bin install` updates a stale global runner).

### Claude Code: guard and check blocks, and Sleep in the band

- **Transcript rows for guard and `check.sh` blocks**: Steer's Claude Code mod
  now places a three-line block in the transcript for each guard block (amber
  shield and rail, what was stopped, and how Claude continues) and each
  `check.sh` Stop block (teal cross and rail, failed checks, and session `run N`
  counter), plus a closing row when `check.sh` passes again or when a repeated
  failure yields at turn end without a fix. Desktop draws no transcript row yet
  in a session with no attached terminal.
- **Sleep and Wake from the band on terminal and Desktop**: after a guard block
  or `check.sh` Stop block, the band above the prompt offers **Sleep 5 min** and
  **Dismiss**, then switches to a live countdown showing remaining time, how
  many commands passed or turns ended, and a **Wake** button. In the Desktop
  app, guard and check offers and countdowns render in the same light/dark
  adaptive vector card as commit reviews. When reviews and fix states overlap,
  the band shows the highest-priority state with up to two status lines
  underneath, and no longer triggers redraws on idle polls.

### Development

- `cli/cmd` tests stub `spawnDetached` so `updateHooks` tests no longer leak
  detached `cmd.test` processes across local `./check.sh` runs; `cli/e2e` adds
  end-to-end `steer review` coverage; `hooks/mod` adds unit suites for
  transcript rows, the sleep band, and idle polling.

## [0.6.0] - 2026-11-25

### Reviewed rules in reports and audits

- **`/steer-report` and `/auto-steer` read a reviewed rule's catches as the
  rule working**: a reviewed rule prompts the commit reviewer to raise its
  class of mistake, so accepted findings go up when the rule does its job.
  Before, audit passes read those catches as recurrences and could propose
  reworking or replacing a working rule, and `/auto-steer` could rework it
  automatically. Both skills now report a catching rule as working and leave
  its text alone. Among review findings, they count a failure only when a
  finding was accepted without a fix (`ACCEPTED, not fixed`), and propose wider `--review-path` coverage when
  a match occurs in files the rule did not cover.
- **`/steer` and `/steer-report` recognize enforced and uncommitted reviewed
  rules**: `/steer-report` no longer treats a reviewed rule under
  `## Steer Rules` as unenforced prose, or proposes a guard to replace it, while
  commit review is active for that harness and, for a project rule, once the
  rule is committed to HEAD. On a clone where commit review is not armed, it
  still flags the rule as unenforced. In `/steer`, asking for a rule that
  already exists on disk as an uncommitted reviewed rule now tells you to
  commit it instead of installing a duplicate.

### Other changes

- **Claude Code: the review band labels subagent reviews and lists hidden
  ones**: when a subagent commits while another review is active, the band now
  shows whose commit is on screen: `subagent · <worktree>` (numbered subagent 1,
  subagent 2 when several subagents share a repository), or
  `main thread · <repo>` whenever another review is also listed. Up to two
  status lines underneath keep any other held or running reviews in view, held
  commits first, with a count when more than two are active.
- **`/steer-report` reads only new rejected review findings**: rejected review
  findings now use the same incremental read split as accepted findings,
  instead of re-reading your entire rejected history on every pass.
  `/steer-report` reads the full rejected dump only on a first run, when
  nothing is new, or when you ask for a full sweep.
- **Self-protection allows `rmdir` on empty directories above protected
  paths**: cleaning up an emptied parent directory such as `.claude/worktrees`
  with `rmdir` after `git worktree remove` no longer triggers a self-protection
  block. `rmdir` removes only empty directories and cannot delete protected
  files; tree removals (`rm -r`, `mv`) above active hooks or settings still
  block. Run `steer hooks rebuild --scope project` in each repository with
  project guards; `steer bin install` rebuilds a stale global runner.

### Development

- `check.sh` adds staticcheck's unused-code report and a check against new
  `os.CreateTemp` replace-by-rename sites; revert-test uses its own trimmed Go
  build cache; e2e no longer fails at random with "text file busy"; the
  repository gains a reviewed rule against copying a sibling variant's body.

## [0.5.0] - 2026-11-23

### New fix tier: reviewed rules

- **A rule the commit reviewer enforces**: some rules have no check or guard
  that can decide them, but a reader of the diff can see a violation. Until
  now such a rule was an instruction rule that nothing enforced. A reviewed
  rule is an instruction rule that the commit reviewer also checks: the agent
  reads it under `## Steer Rules`, and the reviewer gets the same text for each
  commit that changes a path the rule names, or for every commit when it names
  none. A clear violation blocks the commit. `/steer` routes a rule to this
  tier between the guard and the instruction rule, and `steer rules add
  --review-path <path>` or `--review` writes one.

### Pi support

- **Pi is a supported harness**: install Steer with `pi install`. Pi sessions
  run Steer's guards, commit review and `check.sh` runner, and `/steer-setup`
  arms them. Pi loads a new Steer extension only after `/reload`, and runs a
  project extension only in a trusted project; `steer status` names a missing
  step.
- **Pi can be the commit reviewer**: set `reviewer.provider` to `pi` and
  `reviewer.model` to a `provider/id` from `pi --list-models`. The review uses
  Pi's own login and only its read-only tools.

### Other changes

- **Steer's state files are private**: `~/.steer/state` and the commit gate's
  ledger, saved diffs and prompts are now readable only by their owner. Steer
  closes existing state the next time it writes there.
- **Self-protection blocks a patch that moves a protected file away**: run
  `steer hooks rebuild --scope project` in each repository with project guards;
  `steer bin install` rebuilds a stale global runner.
- **A subagent's commits owe their review ledger**: when a Claude Code or Codex
  subagent commits after a blocked review and reports no ledger, its stop is
  refused once, as the main agent's stop already was.

### Removed and moved commands

- **Guard commands move under `steer guard`**: `steer guard register`, `list`,
  `remove` and `test`, beside `steer rules` and `steer check`. The former
  top-level names still work and no longer appear in help.
- **`steer commit-gate mine` is removed**: `steer fix findings` dumps the review
  findings, and every other subcommand was already under `steer fix`.
- **`steer commit-gate status` is removed**: `steer status` reports each
  harness's commit review, and `steer status --json` its ledger and arming.
- **`steer preset` is removed**: a guard an earlier Steer installed from a preset
  is removed with `steer remove <name>`, which its block now names after
  `steer hooks rebuild`.
- **`steer verify` and `steer git-hooks install` are removed**: a pre-commit hook
  that `git-hooks install` wrote still runs, checks nothing and exits 0; remove it
  with `steer commit-gate remove --precommit` or `steer uninstall`. `steer verify`
  in CI now fails.
- **`steer team` is removed**: `steer team lock`, `apply` and `verify` are
  gone, and Steer no longer reads `steer-team.lock.json`. A repository shares
  its fixes as the files committed under `.steer/`, and a change to a team fix
  is a pull request. `steer status` and the dashboard name a lockfile left at the
  repository root until you delete it. A clone no longer installs guards from
  the lockfile, so first register each guard you want in the project and commit
  the guards with the rebuilt runner. The status JSON drops `team` (`status_version` 39).

## [0.4.2] - 2026-11-16

- **The git pre-commit review is removed**: `steer commit-gate install
  --precommit` is gone. Steer records review decisions only from Claude
  Code, Codex and Pi sessions, so a pre-commit review run under any other
  tool never reached `/steer-report`. A pre-commit hook an earlier Steer installed
  no longer reviews: it lets each commit through and prints one line
  saying so. To remove it from a repository, run
  `steer commit-gate remove --precommit` there; `steer uninstall --apply`
  also removes it from the repository it runs in. Both leave a hook you
  edited or one in a hooks directory outside the repository's `.git`. Ledger rows the
  pre-commit review wrote still read as before.
- **Commit reviews record their token usage**: Each reviewer run in a review's
  ledger row now records the tokens that agy, Claude Code, Codex or the API
  reviewer reported, and Claude Code's dollar cost. A field a reviewer does not
  report is left out. An API run's tool use moves onto the same `reviewer_runs`
  entry, and `reviewer_api_runs` is no longer written.
- **Guards can block once per file**: `steer register --once` registers a
  guard that blocks at most once per session, file and repository. After
  the first block, the agent's next edit to that file in the session goes
  through. Use it for a guard whose block is advice that the agent can
  answer by stating its reason and retrying. A tool call that carries no
  session ID is still blocked each time.
- **Claude Code: the review band follows `/clear`**: After `/clear`, the
  band shows only the new conversation's reviews. Before this fix, it kept
  showing the earlier session's reviews, including a held round and the
  reviews from a background subagent of that session.
- **`steer status` names one repair for stale global hooks**: When the
  global guard runners and self-protection differ from the running CLI,
  status now shows one issue for all of them instead of one issue per
  harness. If the CLI is newer, that issue names one `steer bin install`
  and gives the CLI's own path. A stale project guard runner still gets
  its own issue that names a project-scope `steer hooks rebuild`. If the
  CLI is older than the hooks, status names no repair that moves the
  hooks back to an older build.

## [0.4.1] - 2026-11-15

- **Claude Code: checks wait for subagents**: Steer no longer runs
  `check.sh` at turn end while one of that session's subagents is still
  working. This avoids blocking the parent on a subagent's unfinished
  changes. You get a notice when checks are skipped. The next turn that
  ends with no subagent running is checked as usual.
- **Claude Code: subagent review decisions are recorded**: Steer now
  connects a subagent's accepted and rejected findings to its own commit
  reviews, including decisions returned in its handback report. These
  could previously stay marked as missing. To preview recovery from
  retained transcripts, run `steer commit-gate backfill --reresolve`;
  add `--apply` to save the recovered decisions.
- **Claude Code: the terminal review band fits smaller windows**: The
  band hides the model, reviewer and timer as space gets tighter, keeping
  the review result and finding counts visible for longer. Passed and
  unreviewed results also use the full available width, so reviewer
  details no longer disappear while space remains.

## [0.4.0] - 2026-11-13

- **auto-steer skill added**: `/auto-steer` is an optional skill that runs the
  full Steer report pass for you. It audits your installed fixes, finds recurring
  problems in your session and review history, and then installs, repairs or
  removes each fix that meets a stated bar. You answer no questions. At the end,
  one report tells you what changed, what it held back and what is left for you.
  Each change the report lists comes with the steps that undo it, except a
  repair the report says has no undo. When you undo a fix it installed, a later
  pass does not install that fix again.
- **Claude Code - Graphical Review Band**: built with
  [Claude Code Mods](https://code.claude.com/docs/en/plugins/mods/overview). In
  Claude Code, a band above the prompt shows the review round and its reviewers
  while they read. It then shows the result: held with its findings, passed, or not
  reviewed. In the Desktop app, the band is an animated card that follows your
  light or dark appearance.
- **Report passes reach every repository**: `/steer-report` and `/auto-steer` can
  now install and repair project fixes in repositories other than the one where
  you start them. Before, they held those fixes back.
- **Codex: approve Steer's hooks once more**: after you update, open `/hooks` in
  Codex and approve Steer's two hooks again. Steer now gives Codex its own hooks
  file, and Codex links each approval to a file path.

## [0.3.1] - 2026-11-10

### Changed

- The status line names the reviewer's effort and the blocking round limit, for
  example `@ high · 4 rounds`, and reads `5 pending decisions` for the queue.
- `/steer` writes every guard from one general protocol and reads no per-category
  prompt. Facts about Bash calls (tool filters, command position, heredoc bodies,
  comments) are part of that protocol. The headless result drops `prompt_modules`.
- The Go toolchain moves to 1.27.4 for GO-2026-6859 in `net/http`.

### Fixed

- The status line no longer reads `healthy` over an armed commit gate that does not
  review. It warns `reviewer cannot run → steer status` when the reviewer cannot
  start, and names the repair when the harness hook timeout is shorter than a review.

## [0.3.0] - 2026-11-10

### Added

- `reviewer.rounds` sets how many review rounds the commit gate can block, from 1 to
  10. The default stays 4, and the final review after the limit still runs. Each
  review row records the limit in force as `max_firings`.
- At session start and subagent start, an agent whose commit gate is armed receives
  the commit form the gate accepts, so it no longer learns the form from a refusal.
  Codex also receives the absolute `git -C` repository path.
- Review rows record each reviewer run's outcome and elapsed time as `reviewer_runs`,
  and the round's as `review_elapsed_ms`.
- `commit-gate mine findings` and `steer fix match` take `--kind repaired` and
  `--kind deferred`, which split accepted findings by the `ACCEPTED, not fixed`
  ruling. Text listings label a deferred finding `[ACCEPTED, not fixed]`.

### Changed

- Steer ships no presets. A guard that an earlier Steer installed from a preset keeps
  running: `steer preset list` names them, `steer preset disable <name>` removes one
  and `steer preset sync --prune-orphans` removes all of them, archiving each. Each
  command reads one store, the project's by default; add `--scope global` for the
  global store. `steer preset enable`, the bundles and the dashboard's built-in guard toggle are
  removed, and the status JSON drops `presets[]`.
- Self-protection is part of Steer and on by default, where it was installed only
  beside a preset. One global guard runs in each harness where Steer is set up, and
  `steer status` reads it as `posture.protection`. Only you turn it off:
  `steer config set protection.self off`.
- Self-protection leaves harness configuration files (`settings.json`, `hooks.json`,
  `config.toml`) open to Edit and Write. It blocks only a result that drops, moves or
  disables a hook Steer registered. Steer's own files stay closed, and the block
  names the steer command to run instead.
- A review round whose findings are all rated NITPICK no longer blocks the commit.
  The agent sees the findings, the commit proceeds and the review sequence ends.
- The reviewer prompt rates severity by who meets the failure and what it costs, and
  a finding that fits two levels takes the higher. Review rows after this release
  carry a new instrument ID.
- The undecided findings dump lists the findings no `/steer-report` pass read first,
  under `=== new since the last read`, and `/steer-report` reads that section in
  place of the whole pile.
- `steer bin install` and the session-start line say that stale guards need a
  rebuild, and leave a project guard runner's rebuild and commit to you.

### Fixed

- The commit gate refuses a forced add before a commit when it cannot read the add's
  paths. A bundled `git -C sub add -f x && git commit` sent every ignored file in
  the repository, a `.env` among them, to the reviewers.
- The refusal of an unquoted git option value, such as `git -C $D init`, names the
  word and teaches the quoted form.
- `steer bin install` no longer overwrites a file named `steer-self-protection.py`
  that no manifest entry owns. It names what holds the file and the command that
  frees it.

## [0.2.0] - 2026-11-07

### Added

- `steer uninstall` prints every global Steer registration for each agent (commit
  gate, check runner, guard runner, rules section, status line) and removes them
  with `--apply`. A wrapped status line is given back. `--purge` also deletes
  `~/.steer`. Project registrations are committed files, so it names them and
  changes none. Run it before you remove the plugin.
- After a plugin update, the next session start installs the new build to
  `~/.steer/bin/steer`, repoints the hooks and rebuilds the global guard runner, and
  prints one line such as `steer: hooks updated 0.1.7 → 0.2.0`. It acts only where a
  global Steer registration already calls `~/.steer/bin/steer` or runs the global
  guard runner.
- The status line and the commit gate's operator notice name a plugin that you
  removed while its hooks still run, with the uninstall command.
- The audit queue gives each fix a turn, so one busy fix no longer holds the others
  behind its backlog. A fix with three clean readings moves to the reserve. A case
  that an agent contested, stopped on again, hit more than once in a session, or
  whose check detector moved is flagged and read first.
- `/steer-report` reads audit cases in a reader subagent on the same model, up to 12
  cases at 8,000 bytes each, and returns only what needs a decision. A harness with
  no subagent reads 3 cases inline.
- The commit gate tells the CLI reviewers which paths have unstaged edits on a
  staged-only commit, because the copy on disk is not what lands.

### Changed

- A guard command that names no harness (`register`, `remove`, `preset enable`,
  `rules add`, `archive restore`, `hooks sync`, `hooks rebuild`) and the dashboard's
  guard actions write only to harnesses where Steer is set up. Use `--harness` or
  `--all-harnesses` to add a harness. A fresh machine's first guard still reaches
  every installed harness.
- Codex: the project guard runner command finds the repository root, so a session
  started from a subdirectory runs the guards instead of blocking every call. Run
  `steer hooks sync --scope project`, then approve the changed command in `/hooks`.
- Project harness files (`.claude/settings.json`, `.codex/hooks.json`, `.pi/`, the
  project `CLAUDE.md` and `AGENTS.md`) resolve at the repository root from any
  subdirectory, so a sync from a subdirectory no longer writes a second set.
- The commit gate's caller context searches every changed word, weighted by rarity,
  in every language, and says when its search is incomplete.
- `steer status` without `--json` skips the transcript scan. The queue's transcript
  candidate comes from this machine's stored snapshots, and only while a complete
  `steer report refresh` covers the window. The status JSON shape changed.
- A check whose detector you edited stays tracked by its record. Only an id that now
  names another check reads as changed.
- Every skill command runs the launcher's absolute path, so a "don't ask again"
  permission answer applies to later commands.
- The retired Python gate's replay drivers, its Stop-hook recognition and the
  `COMMIT_REVIEW_STATE` fallback are removed. Use `COMMIT_GATE_STATE_DIR`.

### Fixed

- The `python-command-injection` preset and generated Python guards judge a command
  passed as `args=` or `command=`. Run `steer preset sync --scope <scope>` to update
  an installed preset.
- The commit gate refuses an add before a commit that uses a shell glob or brace
  expansion, which it read as a pathspec and so reviewed only part of the commit.
- `steer hooks sync` refuses, and `steer status` warns, when the guard runner stamps
  an old rule on a guard whose source is current. Run
  `steer hooks rebuild --scope <scope>`.
- A guard firing inside a Claude Code subagent is read from the subagent's own
  transcript.
- The review ledger keeps every row once while a rewrite stalls.
- A check.sh block with no session ID no longer takes another session's next Stop.
- `steer bin install` rebuilds a stale global guard runner only in the harnesses
  that register it.
- The possible-commit refusal of an interpreter heredoc names the exit: a file tool
  or a quoted document heredoc.

## [0.1.7] - 2026-11-05

### Changed

- `steer report` marks an instruction bullet cut at 200 bytes with a trailing `…`,
  and `digest_version` is now 8. Run `steer report` again: a stored report is refused.
- Repository checks: the Go detector skips a subdirectory that holds its own `go.mod`
  and refuses a case whose replay embeds files the repository does not. Each Go
  detector needs one `steer check test`, and a check-tier fix reads as an edited
  check until it is registered again.

### Fixed

- The commit gate's preflight accepts `cd /abs/path; git commit`,
  `cd /abs/path || exit; git commit` and `set -e` scripts when the `cd` is plain and
  its target is a directory it can enter.
- The commit gate reads `git diff` with the repository's display settings pinned, so
  `diff.suppressBlankEmpty`, `color.ui=always`, `diff.noprefix` and `diff.external`
  no longer change or drop the diff that reviewers and the fixture miner read.
- The pre-commit install and `steer git-hooks install` refuse to run from inside
  `.git`, where a relative `core.hooksPath` resolved to a directory git never runs.
  A hooks path such as `link/../hooks` resolves through the symlink, as git does.
- `steer verify --staged` reads a staged file whose name starts with a digit and a
  colon, and both modes read the right paths under `diff.relative=true`. Verify warns
  when a file is not UTF-8, because the guard reads a substituted copy.
- The review ledger no longer loses or duplicates a row that is appended while a
  rewrite holds the shard, and two chains with identical blocks in one reply count
  twice, not once.
- `steer report` reads a multi-line guard rule as guard-backed, as sync writes it.
- Repository checks: a Go test that did not finish reads as failed only when it ran
  alone; a failed iteration under `-count` stays failed.
- Codex: a check.sh Stop block after a turn ends no longer anchors to that turn.
- Reviewer settings: a flag named only in a shell comment no longer reads as pinned,
  and the comment's text is not rewritten.
- The TUI reviewer editor records a keep or drop answer only while its question is
  the note on screen.

## [0.1.6] - 2026-11-04

### Added

- `steer report` lists `correction_candidates`: typed messages that a fixed word list
  flags and no correction pattern matched. Each candidate is unconfirmed, and
  `/steer-report` reads each one against its context before it uses it. The index
  stamps a digest of the list as `correction_list`, and `digest_version` is now 7.

### Fixed

- A guard blocks even when it writes to the process's standard output directly, for
  example through a subprocess. That output reached the harness before the deny, so
  the call went through. Output that bypasses `sys.stdout` now goes to stderr, so a
  guard that replied only through file descriptor 1 stops blocking. Run
  `steer hooks rebuild --scope <scope>` to update an installed master.
- Presets skip a malformed edit shape instead of raising, which allowed the edit with
  no audit row. The postinstall guard matches a key written with `\u` escapes, and the
  generation prompt's postinstall snippet gets the same treatment.
- Presets and the generation prompt: the injection reference visitor treats
  `subprocess.call` with `shell=True` as a shell sink, as the preset does.
- A guard file that no manifest entry owns no longer carries another entry's rule and
  identity. Its block footer offered `steer remove` for the wrong file. `steer list`
  shows such a file as `<name>.py (unowned)`.
- Repository checks: a Go detector's digest ignores OS metadata such as `.DS_Store`
  beside an embedded file, so a receipt reads the same on every machine.

## [0.1.5] - 2026-11-01

### Added

- `steer status` leads with one verdict and the version: `healthy`, `needs attention`
  or `could not check everything`. An issue with a known fix names it on one copyable
  line, and `posture.health` in the JSON carries the same verdict.
- `steer status` reads Codex hook approval from the saved hash and the enabled state,
  so an approved hook no longer warns and a hook that is turned off shows as a setup
  step. The check runner is covered too.
- The machine name is pinned in `~/.steer/host`, so a hostname change no longer makes
  this machine's fixes read as another machine's. `steer host --former` declares a
  name the machine used before.

### Changed

- `steer commit-gate remove` needs `--harness` and `--scope`, and a refusal lists the
  registered gates and resolvers. It reports whether it removed anything.
- Repository checks: replay and the detector digest changed, so each Go detector needs
  one `steer check test`. A check-tier fix reads as an edited check until it is
  registered again.
- `steer remove` refuses an entry that names the manifest, the master or a file that is
  not `.py`, and it refuses a guard file with no id of its own.

### Fixed

- A Claude Code project guard runner works from any directory. A `cd` into a
  subdirectory failed every later tool call. `steer hooks sync` or `steer bin install`
  rewrites the registration.
- `steer remove` and `steer test` take an exact id first. On a store where an entry
  names another file, the confirmation and `steer test` could read the wrong guard.
- `steer list` shows the id and rule of the entry that owns each file.
- Guard file ownership follows the entry key, so a second id cannot overwrite a guard.
  A preset whose id changed now converges on sync.
- `steer verify --staged` and `--changed` read paths with non-ASCII characters. The
  pre-commit hook refused such a commit even with no guards.
- A multi-line manifest rule syncs as one bullet. It could grow the section on each
  sync or stop later syncs.
- Presets and the generation prompt: the injection reference visitor forgets a
  shell-safe proof when its name is rebound, including `def`, `class` and match names.
- Security: a project store refuses a linked `.gitignore`, `.steer/checks` or check
  manifest, and fixture writes refuse a linked `.steer`. A fixture's hook must be a
  guard name, and the audit reader treats a linked sidecar as damaged.
- `steer check install`, `steer statusline install` and `steer commit-gate install` no
  longer leave `.steer/hooks/.gitignore` in a repository with no guards.
- Commit gate: a denied commit from a subdirectory no longer reports every committed
  project addendum entry as removed.
- Repository checks: Go detector replay keeps `//go:embed` lines, handles a local named
  like an import, and refuses a name that means two packages. Replay keeps the
  detector's mode and compares it again immediately before the check.
- `steer status` prints the hooks install first, because a rebuild before it embedded
  the old runtime. The fix for a check runner that never ran is now a real command.
- Dashboard: the reviewer editor accepts a name that starts with `d`, and an arrow key
  no longer answers the carry question before it is asked or clears the model.
- Stored diffs keep hunk content across a blank context line, reviewer flag removal
  reads shell escapes, a long instruction bullet is cut on a character boundary, and
  `steer audit` counts a repeated Codex Stop block with no turn id.

## [0.1.4] - 2026-10-30

### Added

- Commit gate: an `openai-compatible` reviewer provider reviews through an API key,
  with no reviewer CLI installed. It works with an OpenAI-compatible endpoint, such
  as OpenRouter, over https (plain http only on a loopback host). Set
  `reviewer.api.base_url` and a model; `/steer-setup` covers the path.
- `steer reviewer key set` stores the API key in
  `~/.steer/credentials/reviewer-api-key`. It reads from a terminal with no echo and
  refuses a pipe. The key can also come from the variable that
  `reviewer.api.key_env` names, and it never goes in `config.json`.
- `reviewer.api.tools` (`off`, `auto`, `required`; default `off`) lets an API
  reviewer call `read_file`, `grep` and `list_files` over each file as the commit
  lands it. Tools send more code to the endpoint and multiply the input tokens.

### Changed

- The commit-review ledger now has one lock for appends and rewrites, and the
  resolver reads under it. A binary older than 0.1.4 honours neither lock, so run
  `steer bin install` after the plugin update to keep the plugin copy and the stable
  executable on one version.
- The Go toolchain moves to 1.27.3 for GO-2026-6809 in `crypto/x509`.

### Fixed

- `steer git-hooks install` writes where git runs hooks. It reported success for a
  hook git never ran under `core.hooksPath`, and it failed in a linked worktree.
- Fixture runs and `steer test` read a guard's decision from stdout alone. A warning
  on stderr could turn a deny into an allow, and stderr that quoted a block could
  read as one.
- Presets: the postinstall guard checks the raw text of content that decodes to any
  JSON shape. Content that decoded to a non-object allowed the edit silently.
- Presets: the injection guard forgets a shell-safe proof when its name is rebound.
- Presets: self-protection reads every `steer` word in a command past its flags and
  shell punctuation, so those forms no longer hide the removal of a factory hook.
- Repository checks: a Go test unfinished when its test binary exits reads as failed
  and keeps the crash output. It read as unavailable before.

## [0.1.3] - 2026-10-26

### Changed

- A check.sh Stop block now names the other sessions that ran checks in the same
  working tree in the last hour. It tells the agent not to edit their work, and to
  record a contest when the failure does not come from its own task.
- The README's Update section gives the Claude Code commands that start a plugin
  update.

### Fixed

- `steer status` no longer offers the `bin install` of an earlier Claude Code
  plugin copy that the plugin cache keeps after an update.
- Commit gate: a Claude Code subagent keeps its own commit chain, so its first
  commit no longer reads as a retry of its parent's denied commit.
- Commit gate: one large caller file no longer keeps every later caller out of the
  review context.
- Commit gate: a ledger round that names no verdict, such as "see above", no longer
  counts as a round with zero concerns.
- Field counts no longer drop a finding when two chains ledger the same concern
  text in one reply.
- `steer status` and the dashboard read project registrations at the repository
  root when run from a subdirectory.
- `steer team lock`, `apply` and `verify` keep `steer-team.lock.json` at the
  project root, not in the working directory.

## [0.1.2] - 2026-10-25

### Changed

- Commit gate: before the author repairs a review finding, it must name the
  requirement that makes the repair necessary: the user's request, or code, docs or
  tests that existed before the change. Reviewers often construct edge cases that
  the repository never has to support. The author repaired them anyway, which
  added rounds and code without fixing a real failure. A finding with no such
  requirement can stay accepted but unfixed when the code stops safely on that
  input.
- Commit gate: a commit whose `cd` may not have run, or may have failed, is refused
  until it is rerun as `cd /path && git commit` or with `git -C`.

### Fixed

- Commit gate: a commit of a file with a non-ASCII name was reviewed without that
  file, or skipped as empty.
- Commit gate: a backslash escape in a path, a message or the `git commit` words
  could hide the commit or its repository from review.
- Commit gate: a commit whose `git` subcommand comes from a variable or an escape
  is refused as a possible commit.
- Commit gate: an exclusion pathspec in one `git add` no longer hides files that a
  later `git add` stages.
- Syncing the `## Steer Rules` section no longer deletes the headings and text after
  it.
- `steer verify` no longer writes synthetic firings into the live audit log.

## [0.1.1] - 2026-10-19

### Added

- `steer --version` prints the version, commit and build date of the running build.

### Changed

- `steer bin install` is the upgrade step after a plugin update: it also rebuilds a
  global guard runner built by an older Steer, and prints the rebuild command for a
  stale project runner, which the repository commits.
- The session-start message after a plugin update names the updated plugin's
  `bin install` command, and names a rebuild for every stale scope.

### Fixed

- Codex: a hook trust record counts under either spelling of a linked path.
- `/steer-setup`: a reviewer test that fails in Codex's network-off sandbox says so.

## [0.1.0] - 2026-10-17

First public release.

[0.9.0]: https://github.com/steer-sh/steer/releases/tag/v0.9.0
[0.8.0]: https://github.com/steer-sh/steer/releases/tag/v0.8.0
[0.7.0]: https://github.com/steer-sh/steer/releases/tag/v0.7.0
[0.6.0]: https://github.com/steer-sh/steer/releases/tag/v0.6.0
[0.5.0]: https://github.com/steer-sh/steer/releases/tag/v0.5.0
[0.4.2]: https://github.com/steer-sh/steer/releases/tag/v0.4.2
[0.4.1]: https://github.com/steer-sh/steer/releases/tag/v0.4.1
[0.4.0]: https://github.com/steer-sh/steer/releases/tag/v0.4.0
[0.3.1]: https://github.com/steer-sh/steer/releases/tag/v0.3.1
[0.3.0]: https://github.com/steer-sh/steer/releases/tag/v0.3.0
[0.2.0]: https://github.com/steer-sh/steer/releases/tag/v0.2.0
[0.1.7]: https://github.com/steer-sh/steer/releases/tag/v0.1.7
[0.1.6]: https://github.com/steer-sh/steer/releases/tag/v0.1.6
[0.1.5]: https://github.com/steer-sh/steer/releases/tag/v0.1.5
[0.1.4]: https://github.com/steer-sh/steer/releases/tag/v0.1.4
[0.1.3]: https://github.com/steer-sh/steer/releases/tag/v0.1.3
[0.1.2]: https://github.com/steer-sh/steer/releases/tag/v0.1.2
[0.1.1]: https://github.com/steer-sh/steer/releases/tag/v0.1.1
[0.1.0]: https://github.com/steer-sh/steer/releases/tag/v0.1.0
