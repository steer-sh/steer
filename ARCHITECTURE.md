# Steer architecture

This document describes Steer's current component boundaries and the invariants
that cross them, with pointers to the owning source and tests. Constants and wire
schemas live in that code; the reasons behind a design live in its commits.

## Distribution and installation

The plugin bundles skills, a launcher, platform binaries, a cadence SessionStart
hook and a SubagentStart hook that carries the commit gate's command form. Guard and
commit-gate activation are explicit setup operations.
`skills/steer-setup/SKILL.md` handles reviewer selection and installation;
`skills/steer/SKILL.md` routes a rule to a tier and handles guard generation and removal,
and `skills/steer-report/SKILL.md` reads the queue and evidence to propose interventions.
Both route through `skills/steer/prompts/routing.md`; `/steer-report` reads it as a
sibling, so the two skills ship in one bundle. `skills/steer-review/SKILL.md` runs
the [branch review](#branch-review) before a pull request.
`skills/auto-steer/SKILL.md` holds no pass of its own: it reads the `steer-report`
files as siblings and supplies a decision policy for each point where that pass
asks the reader. Its bar to install is stricter than the report's bar to show, a
finding that misses it is listed for the user, and the skill never commits: its
closing report names each change with the command that undoes it. It acts in every
repository its evidence names by running each command with `steer -C <root>`, and
holds a repository where `steer uncommitted` lists a file Steer writes that already
carries uncommitted changes.

The two marketplace manifests and two root plugin manifests describe one identity:
`.claude-plugin/marketplace.json`, `.agents/plugins/marketplace.json`,
`.claude-plugin/plugin.json`, and `.codex-plugin/plugin.json`. Pi installs the
same root as a git package (`git:github.com/steer-sh/steer@release`) and reads the
root `package.json`, whose `pi` key lists the same skills and one extension,
`pi/steer-session.ts`. That extension runs the copy's `report cadence` at
`session_start`, Pi's counterpart of the plugins' SessionStart hook. The guard,
commit-gate and check extensions are never in the package: Steer generates each one
with its commands and timeouts baked in, and Pi would load a package copy beside a
generated file, running the channel twice.
`cli/internal/plugindist/` pins identity, declared paths and bundled hook wiring.
`scripts/steer` selects `bin/<os>-<arch>/steer` on macOS and Linux and refuses
any other OS in one line; `scripts/steer.cmd` is the same refusal.
`cli/build.sh` builds those artifacts with cgo disabled and stamps
`internal/version`; `main` does not track them. `scripts/check-binaries.py` checks
each artifact's target, cgo setting and stamps before a release publishes it. Both marketplace entries use a `url` source with `ref: release`, a
branch `.github/workflows/release.yml` replaces on each `v*` tag with one parentless
commit: the tagged tree plus `bin/`. The same run publishes a GitHub Release whose
notes are the tag's `CHANGELOG.md` section, with one archive per binary and their
checksums; each archive carries `LICENSE` and `THIRD_PARTY_LICENSES` beside the binary; a tag with no changelog section fails before the branch moves.
`scripts/preflight-release.py` checks the listing
on the default branch and the bundle on that ref. The Windows
build-tag files stay, and `check.sh` vets the module under `GOOS=windows`.
Bundled commands resolve the plugin root through
`${PLUGIN_ROOT:-$CLAUDE_PLUGIN_ROOT}`. Skills cannot: neither harness exports a
plugin root to the agent's shell. A skill writes each Steer command as
`<STEER_BIN> …`, and the agent fills in the launcher's absolute path: Claude Code
substitutes `${CLAUDE_PLUGIN_ROOT}` into SKILL.md text, and on Codex the launcher
is two directories above the skill. A skill command carries no shell variable,
because a permission rule matches command text and Claude Code will not check a
braced expansion, so a user's approval of the launcher could never be saved.

`cli/internal/steerbin/` owns the stable installed executable at
`~/.steer/bin/steer`. `HookCommand` supplies commands to CLI and dashboard
registrations, with a reported PATH fallback if installation fails.
`steer bin install` copies the binary and relinks Steer-owned registrations;
custom wrapper commands retain their ownership. It then rebuilds a global guard
master whose runtime differs from the installed binary's, and only names the
rebuild of a stale project master, which the repository commits. A plugin
update refreshes the harness's cached copy alone, so the SessionStart cadence
runs the same install from the updated copy (`updateHooks`). It acts only from
the newest copy whose release is ahead of the stable executable's, so an older
copy never moves the hooks back and a development build, which has no order, is
never overwritten; only where a global registration already calls the stable
executable or runs a global master, so a machine never set up, or fully
uninstalled, is left alone; and only while it holds `~/.steer/bin-install.lock`,
which a manual install takes too. It places the binary last, through a rename,
so an install that stops early leaves the hooks on the old build and the next
session repeats it, and it leaves the rebuilt master's fixture rerun to a detached
`steer fixture verify` to stay inside the hook's timeout. A failure falls back to
the notice naming the copy's `bin install`. Guard master registration is
separate: project store paths can remain relative, while global and bridge paths
can be absolute. Reviewer flags in older registrations are stripped
when repointing because those flags would override operator settings.

Removing the plugin runs no Steer code, and a machine can run Steer with no
plugin, so the stable executable never reads a missing plugin copy as a removal.
`steer uninstall` is the removal: it reads each harness's global gate, check
runner, guard master, rules section and status line through the readers status
uses, removes the Steer-owned ones, and reads them again before it reports
success; a file a reader cannot load is an item whose removal fails, never an
empty reading. Project-scope registrations are committed, so it names the current
repository's and changes none. It removes a pre-commit hook only when the hook
lies in the repository's git common dir and equals a script Steer writes (the hook
of the removed `git-hooks install`, or of the removed pre-commit review); any
other Steer-marked hook is named and kept. Those hooks still run `steer verify
--staged` and `steer commit-gate precommit`, hidden commands that exit 0, because
git refuses the commit on any other exit, and name `steer commit-gate remove
--precommit`, which deletes either hook from one repository under the same
equality test. `steer verify` without `--staged` exits 1, so a CI job that still
runs it fails rather than passing unchecked. The repository's check adoption is
machine-local too, so a full uninstall removes it; an instruction document that
links to another harness's survives a one-harness removal. `~/.steer` stays unless `--purge` is
given, which is refused while another Steer registration or a kept hook still
needs it.

`hooks/hooks.json`, the hooks file the Claude Code manifest names, also names one
Claude Code mod under `modules` (`hooks/mod/register.tsx`). Codex refuses a hooks
file with that key and then loads none of the plugin's hooks, so the Codex manifest
names `hooks/codex.json`, the same file without `modules`. The mod is a view
of state Steer writes: it draws a band above the prompt from the commit gate's live
review file and handles no tool event and no `classic.*` event, because a tool
handler runs ahead of every settings hook and Steer reports a mod that has one as an
exposure. It handles no gating event either, such as `prompt.submit`, which
`scripts/check-mod.py` refuses when the validator lists it as one; it observes
`turn.start`. Enforcement stays in the settings hooks and the CLI, which every harness
shares. `hooks/mod/marks.ts` holds the colours and pixel marks, drawn as terminal
half-block cells. `hooks/mod/vector.ts` holds the Desktop app's drawings: `Svg`
documents for the band's ground, its rail, the book, each run's pulse, the guard's
shield and the check's box. Each drawing carries its light and dark shades and picks
one through `prefers-color-scheme`; `hooks/mod/card.tsx` lays every Desktop band out
as one card (tinted ground, wash, sky, rail, mark, lines).
Desktop restarts an image's animations at each redraw, so the Desktop band shows no
running clock and redraws only on a change of state; the animations are placed by the
time since the state first drew, so such a redraw continues them. Other hosts get the
same band as text and colour. A session holds one live file per agent and repository,
and the band draws one of them: the newest running review, else the newest ended one.
It names the agent and repository of a subagent's review, and of any review while
another is listed, and gives the held and running reviews it hides at most two status
lines.

The mod also places one transcript row (`$.ui.place`) for each guard block and check
Stop block in the session, and one when the turn first ends after a block: check.sh
passes again, or the Stop runner yields on the same failure (`hooks/mod/rows.tsx`). It writes no file for them: it reads the records Steer already
keeps, the guard stores' `steer-audit.jsonl` and the check state's `runs.jsonl` and
`executions.jsonl` (`hooks/mod/blocks.ts`). It watches the session's repository, each
repository a review, a guard row or a check run names, and each check-state directory
whose runs changed after it started watching. Each poll reads only the bytes a record
gained, and a block recorded more than a few seconds before the mod started watching
gets no row. The terminal row draws the guard's shield or the check's box in pixels,
Desktop draws them and the rail as `Svg` with no card ground, and other hosts draw the
row's text and rail alone. The engine (2.1.331 and 2.1.332) answers `$.ui.place` with
`isPlaced: false` where no terminal is attached, so a Desktop-only session draws no
row yet.

After each guard block or check Stop block, except the self-protection guard's, the
band offers to sleep that guard or that repository's check.sh (`hooks/mod/fixband.tsx`,
`hooks/mod/sleep.ts`). The offer stays until Dismiss or until a main-loop turn starts
from typed text (`turn.start`, which a Stop block's continuation starts with none). Sleep
and Wake run `steer sleep` or `steer wake` through `$.process.run`, with the stable
executable when it is installed and the plugin's launcher otherwise; the mod never
writes the sleep itself. It reads the session's sleep records back each poll and shows
a one-line countdown with the calls the guard let through (its `slept` audit rows) or
the turns that ended (`slept` runs), and a short line for a few seconds when check.sh
passes again. The band has one slot (`hooks/mod/band.ts`): the most urgent state is
drawn in full, in the order offer, running review, held review, countdown, then a short
state, which takes the slot only alone; the reviews count as one state ranked by the
one the review band would draw, so their own order is unchanged. Every other live state
gets one status line in its hue, two at most, and only the full state's mark moves.
On Desktop a guard or check state takes the review band's card in its type's hue (a
sleeping countdown in a dim one), with the mark beside its lines and native buttons;
each mark moves once, from the time the state first drew, then stands still.

Each install from another path adds that path, as `os.Executable` reports it, to
`~/.steer/bin/source`, and `bin install` adds every active plugin copy it finds. When a recorded path lies in a harness's plugin cache and
the harness's own install record (`installed_plugins.json`, the `plugins` table
of Codex's `config.toml`, the `packages` list of Pi's `settings.json`, read
through the `git/<host>/<path>` clone each git source names, where a listed clone
with no readable `package.json` counts as Steer when a recorded path lies in its `bin/`,
or Copilot CLI's records, where `config.json`'s `installedPlugins` names a copy and a
plugin its directory marketplace names by path is loaded in place and listed only in
`settings.json`, and a disabled plugin counts as removed because `copilot plugin
uninstall` only disables one it loads in place) no
longer names Steer
while its global configuration
still calls Steer, `status.RemovedPlugins` names that harness: the status line row
and every commit the PreToolUse gate reviews name
`steer uninstall --harness <id>`. This is a notice and never a removal, because an
update or a disabled plugin can read the same way for a moment. An uninstall for
that harness drops its paths; `bin install` run from the stable executable clears
the record, which is how an operator keeps the hooks.

## Harnesses and storage

`cli/internal/harness/` is the registry and registrar contract. It owns harness
identities, capabilities, instruction paths, environment overrides and detection.
Concrete adapters under `internal/claude`, `internal/codex`, `internal/pi`, and
`internal/gate/` own their configuration and event formats.
`STEER_HARNESS` resolves ambiguity when multiple session markers are present.
Pi uses `.pi` in a project and `~/.pi/agent` globally; Pi and Codex share project
`AGENTS.md` but have separate global instruction documents. Pi is optional
(`harness.Optional`): help text and messages offer it like the other two, but a
status reading names Pi only where its configuration directory exists or a Pi
registration or evidence for it does (`harness.Unlisted`), and
`guardscope.HookRegistrars` returns it only where that directory exists, so a
machine without Pi gets no Pi rows and no Pi files. The rules reading still needs a
Steer rule in Pi's document. A Pi that registers no runner in a scope
(`MasterRuntime.Unarmed`) can read detached there, but health, the detached-runner
notice, the dashboard's issue list and Fixes, and repair targeting leave it out, so
an installed Pi the operator never armed is offered for arming, never reported as
broken, and never registered by a repair aimed at another harness.

Copilot CLI is optional in the same way, and it registers guards, the commit
gate and the Stop check runner. It runs a
repository's `.claude/settings.json` hooks under Claude Code's event and field
names and reads its `CLAUDE.md`, so its project scope is Claude Code's
registration: `copilot.Registrar` hands project calls to `claude.Registrar`, and
status gives Copilot no project rows where Claude Code is installed. Without
Claude Code, Copilot keeps its project rules row, and its guard-runner row while
the project registers no master, which offers the arming. A Claude Code project hook on an event
Copilot emits runs under Copilot too, the commit gate's PreToolUse hook and the
Stop check runner included, and records its work as Copilot's: Copilot sets
`COPILOT_HOOK_DEPTH` in every hook it starts and not in the agent's shell, and a
hook invoked as Claude Code under it records `copilot` (`harness.Recorded`, the
runtime's `steer_harness`). The commit gate keeps Claude Code's payload and reply
there and reads no author fields or ledger from Copilot's transcript; the ledger
backstop checks no Copilot release, whose payload names no transcript, the resolver
stamps such a row's miss `no-reader` (`gate.LedgerMissNoReader`) because Copilot lacks
`harness.Capabilities.LedgerHarvest`, which
`mine.ChainEvidence` grades as an outcome not read. The session miner and the
firing audit do read Copilot's transcript (see
[transcripts](#transcripts-and-session-evidence) and [firing audits](#firing-audits)). A Claude Code
project row's observed reading in status counts Copilot's reviews and runs, and
`guardscope.Guarded` counts that registration for Copilot where Copilot is
installed. A second project hook under `.github/hooks`
would run the master twice per call. Globally it reads neither `~/.claude` file,
so Steer owns `~/.copilot/hooks/steer-guards.json` whole (its PreToolUse hook runs
the master with `--harness copilot`) and writes rules to
`~/.copilot/copilot-instructions.md` (`Harness.GlobalInstructionFile`). Its global
commit gate is a second file Steer owns whole, `~/.copilot/hooks/steer-commit-gate.json`:
one PreToolUse hook under the `Bash` matcher running Claude Code's review
(`copilot.GateArgs`) with the reviewer's wall clock as `timeoutSec`, and no
resolver, because the resolver reads no Copilot transcript. Its `--unless-project-gate`
answers nothing where the payload's directory registers Claude Code's project gate on `Bash`
with a steer command that resolves here,
which Copilot runs for the same call. Its global Stop check runner is a third,
`~/.copilot/hooks/steer-checks.json`: one Stop hook running Claude Code's runner
(`copilot.RunnerArgs`) with the runner's registered timeout, whose
`--unless-project-runner` answers nothing where Claude Code's project runner
would run at the same Stop. Both stand-asides are `copilot.ProjectChannelRuns`
(`cli/internal/copilot/trust.go`). Copilot runs a repository's hooks only in a
folder it trusts, and a hook can read only the trust Copilot saved: the
`trustedFolders` list in `config.json` under the Copilot home must name the
repository root itself, so trust granted for one session (`--trust-folder`)
leaves both hooks running. The project hook must then pass
`claude.ProjectChannelRuns`: type `command`, not async, under the channel's
matcher (on Stop, an entry for every agent), a steer executable that resolves
here, exactly the channel's arguments, and a timeout no shorter than a review's
or a run's, because Copilot lets a call through when a hook times out.
`checkscope.Armed` credits Copilot with Claude Code's project runner by
`claude.ProjectChannelRuns` alone, without the trust test. Every file goes through one
`ownedFile` (`cli/internal/copilot/hookfile.go`), which replaces, rewrites or
deletes a file only while it holds Steer's one hook and nothing else.
`--harness copilot --scope project` arms Claude Code's project gate or runner instead. Copilot CLI
sends its apply_patch call as tool `Edit` with the patch string as `tool_input`,
which the runtime parses like Codex's patch.

Codex keys each hook approval by event, entry index and handler index, and hashes
the handler definition, not the script it runs. A Codex registration therefore
rewrites a Steer handler at its existing entry (`codex.upsertEntry`) and appends
only when none is there: a handler that moves voids its own approval and that of
the handler taking its place, and Codex then skips both until `/hooks`.
All Codex hook mutations share `codex.save`, which refuses a symlink at a
project's `.codex` directory or `hooks.json` before creating a temporary file.
Pi guard and gate mutations share `pi.refuseLinkedBridge`, refusing project
links at `.pi`, `extensions` or the bridge file before creating or removing files;
`pi.writeBridge` checks the same boundary. Global configuration retains
operator-selected paths, including symlinked homes.

`internal/steerpath/` is the common path entry point. Two stores have different
migration ownership:

- `internal/statestore/`: evidence under `~/.steer/state/<component>`.
  Reads may fall back to a populated legacy `~/.claude/state/<component>`.
  `Prepare` copies the component before writing the `.steer-state` marker last;
  `PrepareAll` prepares all components. Writing entry points call `prepareState`
  before resolving paths. Reads leave migration to writers.
- `internal/hookstore/`: project/global guard stores under `.steer/hooks` and
  `~/.steer/hooks`. A project store belongs to a repository: `steerpath.ProjectRoot`
  anchors it at the repository containing the working directory, so a command run
  from a subdirectory reads and writes the same store as one run from the root.
  The root flag `-C <dir>` makes `dir` the working directory before any command
  resolves a path, so it addresses another repository's store the same way.
  Three forms of that path are distinct. `HooksDir` is the filesystem path.
  `hookstore.MasterRegistration` is what a registration names: relative to the
  directory holding the harness config. A harness runs a hook in the session's
  working directory, not that directory, so a command must anchor the path itself
  wherever the two can differ (Claude Code and Codex, below); Pi loads `.pi/` from
  its working directory only, so its bridge's relative path holds. That directory
  is the project root too:
  `steerpath.ProjectConfigDir` places every project `.claude`, `.codex`, `.pi` and
  instruction document there, so a command run from a subdirectory reads and
  rewrites the root's registrations and never creates a second set beside it.
  A path the operator types, such as `--target`, still resolves against the working
  directory. A comparison against a registered value uses
  it on both sides. Claude Code runs a hook in the session's current directory, which
  a `cd` moves, so its command prefixes the path with `$CLAUDE_PROJECT_DIR` and
  `Registrar.RegisteredMasterPath` removes the prefix on read. Codex loads the root's
  `.codex/hooks.json` in a session started from a subdirectory and runs the hook
  there, with no variable naming the root, so its POSIX command prefixes the path
  with `$(git rev-parse --show-toplevel 2>/dev/null || pwd)/`, the shell form of
  `ProjectRootOf`; a Windows host keeps the bare path. Both harnesses' registrars
  report `MasterCommandStale` for a registration naming the right master in an older
  form, which sync and `steer bin install` rewrite. Each resolver has an `…In`/`…Of` form taking that directory, so
  a registrar handed another checkout resolves that checkout's store rather than
  the process's.
  `steerpath.ProjectHooksRel` is the repository-relative path a git object read or
  another checkout's store is addressed by; it never depends on the working
  directory. Legacy `.claude/hooks` is eligible while it has the manifest
  and the neutral store does not. Migration copies manifest-owned guards, each
  manifest key's `fixtures/<hook>.json`, the master and audit log, landing the
  manifest last.
  `Prepare` also keeps a store `.gitignore` that names both evidence paths,
  `steer-audit.jsonl` and `steer-audit-payloads/`, adding whichever a store is
  missing: a project store is committed, and its firing evidence is machine-local.

Both migrations retain legacy files and preserve files already in the destination.
A retained legacy master can still be registered, so diagnostics read
`Registrar.RegisteredMasterPath` and the audit log beside that master.
Store location alone cannot identify what a harness executes.

A third migration crosses harnesses instead of stores. `steer check migrate`
imports a personal check gate: the approval list at
`~/.claude/check-gate-approved.txt` becomes adoption, one `checks.Adopt` per
approved root, so every import validates and runs the oracle in isolation. That
gate's Stop registrations, found by `checks.IsPersonalGateCommand` through each
adapter's `StopHookMatching`, are replaced by the Steer runner only once no
approved repository with a `check.sh` is still unadopted; until then both would
run `check.sh` at every Stop, and the personal hook is the one that must stay.
Nothing changes without `--apply`, and neither the approval list nor the hook
script is deleted.

## Guards and instructions

One store per scope holds guards, `steer-manifest.json`, the generated
`steer-hooks.py`, fixtures and `steer-audit.jsonl`. Each harness separately
registers the shared master. The registrar contract owns master registration,
instruction synchronization and reading registration back.

`internal/claude/lifecycle.go`, `rules.go` and `sync.go` compose store mutations
with harness updates. These are sequential writes across artifacts and targets,
not one transaction; synchronization and rebuild are retry paths. A manifest
write can therefore land without the master rebuild after it, so the master
comparison reads each guard's `STEER_HOOK_META` stamps against the manifest as
well as its embedded source, and sync refuses a master that disagrees with
either. `SyncTargets` derives `## Steer Rules` from `ManifestRules`;
`internal/instructions/` replaces that managed section while preserving surrounding
prose. Rebuild and removal retries also synchronize it. Handwritten lines inside
the managed section do not survive regeneration. The section ends at its
`<!-- end-managed-by-steer -->` marker. A section written before that marker ends at
the next level-1 or level-2 heading, and is rewritten only while it holds nothing
but blank lines, the open marker and bullets; any other line there, or an end
marker past that heading, refuses the write, because it may be the user's. The
boundary search reads lines, not Markdown, so a fenced example of the section is
not told apart from the section. A symlinked document is written
at its target so the link survives; under project scope `steerpath.LinkBound`
bounds that target to the repository, which carries the link. `claude.SaveSettings`
applies the same bound to a project `.claude/settings.json`, and keeps a backup
only of the global file: a project's file has its repository's history.
`steerpath.Within` places a file not yet written by its directory, so a linked
`.claude` leads outside too.

A project manifest is a file a repository carries, so the guard names in it are
untrusted input to every reader that joins one to the store directory.
`hookstore.EntryFileName` is the one validator: a key or a `file` value that is
not a single path element is refused, never repaired, and `LoadManifest` refuses
the whole file rather than dropping the entry. The readers that decode a manifest
or an archived entry without `LoadManifest` — `internal/hookstore`'s migration,
`gate/mine`, `claude.restoreGuard` — call it directly. Reads that copy a guard
into the archive go through the store root, because a plain name can still be a
link out of the store. Writes are stricter: `hookstore.WriteFile` refuses a
symlink at the file or at its directory, and `hookstore.Prepare` refuses a linked
store directory and, under project scope, a linked `.steer`. A guard file, the
manifest and a fixture file go through `WriteFile`; the master is renamed into
place, which replaces a link instead of following it. Status reports a refused
store in `store_problems` instead of an empty inventory.

The manifest has `hooks`, prose-only `rules` and `review_addendum` entries
(`internal/claude/addendum.go`). Ids are mutually exclusive across the three at
every installation boundary. Rule and addendum text is stored so its normalized
digest can be recomputed; duplicate normalized text under another id of the same
kind is refused. Addendum entries derive no harness document; the commit gate
reads them. A rule with a `review` section is a reviewed rule: it derives its
`## Steer Rules` line like any rule, and the commit gate also reads it. Its
`paths` follow `internal/reviewpath/`'s grammar, which the store validates on
write and the gate matches on review; a rule with no paths reaches every commit.
It archives as an instruction rule (`tier.Archived`). Its author reads the
working tree and its reviewer reads HEAD, so a reader of a project reviewed
rule compares both, and a change to one asks for the manifest commit.
A guard's registered id can differ from its file stem. Resolution, firing
metadata and fixture verification keep the registered id; embedded sources keep
file-stem keys. An exact id resolves to its entry's file ahead of any stem match,
and a file no entry owns is refused when its stem is another guard's id. Such a
file is listed and stamped in the master as `<file> (unowned)`, a name outside
the guard-name charset, with no entry's rule or source, so its firings never name
that guard. A filename replacement retires the previous file before updating
the manifest and leaves no removal archive, like a same-file upsert.
A prose edit does not consolidate the master or invalidate unrelated guard tests.
Removing a shared artifact removes its derived rule for every target, including
Pi and Codex's shared project document.

A removal archives the fix before it deletes it. `internal/archive/` writes an
entry to `archive/<id>/<entry>/` in the store that owns the fix, with an
`archive.json` that holds the tier, the manifest entry, the removal time, the
reason and the parts it did not find. `RemoveManagedHook` also stores the guard
file and its fixtures; `RemoveManagedRule` and `RemoveAddendum` store only the
manifest entry, which holds the text. One archive id can hold entries of
different tiers over time, and the entry's tier tells them apart. The entry is written to a
temporary directory and renamed into place, and a failed write stops the removal.
Store readers skip subdirectories, so an archived guard never reaches the master.
Only a guard this binary ships removes without an archive
(`RemoveOptions.ShippedCopy`, which turning self-protection off sets); a pruned
orphan is archived. A project archive is committed with
the store. Steer ships no presets: a guard an earlier Steer installed from its
catalog keeps `source: factory` and is an orphan that keeps running until
`steer remove <name>`, the removal its block names, archives it.

Self-protection (`internal/protection/`) is a guard Steer owns: `source: steer`,
id `steer-self-protection`, in the global store only. It is on unless
`protection.self` in `~/.steer/config.json` is `off`, and `protection.Reconcile`
installs, updates or removes it to match through `internal/builtinguard/`, which
owns the store reading and lifecycle of a guard Steer ships, registering the master only in
`status.SetUpTargets`, the harnesses that already hold a global Steer
registration; with none it writes nothing. `steer bin install` (and so the
SessionStart update), `steer config set protection.self` and
`steer hooks rebuild --scope global` run it, so a machine whose only Steer fixes
are checks and reviews still holds one guard and a registered master. The guard
is lexical and best-effort: it matches protected files by full path, resolving a
relative one against the payload's `cwd`, in two classes. Steer's own files (the
global store's master, manifest, audit log and the file of every guard Steer
ships in its binary (`policy.All`), its own among them,
`~/.steer/config.json`, the current repository's stores, and the Pi bridges
`steer-guards.ts`, `steer-commit-gate.ts` and `steer-checks.ts` in Pi's global and
the repository's `extensions` directories, where they carry Steer's stamp)
are closed to every change, and the block names the steer command the user runs
instead. Harness configuration files (`~/.claude/settings.json`, the repository's
`.claude/settings.json` and `.claude/settings.local.json`, `$CODEX_HOME/hooks.json`
and `config.toml`, the repository's `.codex/hooks.json`, Pi's `trust.json` and `settings.json`) stay open to the Edit and
Write tools: the guard reads the file on disk, applies the edit, and blocks only a
result that drops a hook command Steer registered (one naming `steer-hooks.py` or
`~/.steer/bin/steer`, or whose first word is a steer executable) or moves it to
another event, matcher or field, counted per occurrence, sets
`disableAllHooks`, or, in `config.toml`, turns off `[features] hooks` or
`codex_hooks`, or removes, changes or sets `enabled = false` on a
`[hooks.state."<hooks.json>:<event>:<entry>:<handler>"]` record whose handler is
Steer's, or, in Pi's `trust.json`, leaves a project holding a Steer bridge without
the nearest saved decision granting it, declines it, or takes back a grant on that project or a
parent of it, read for the current repository, each directory either side names and
each project whose bridge `~/.steer/state/pi-loads/` records loading; a whole file
that is not an object of boolean or null decisions holds no grant, and a hunk out of
its context is applied to the file on disk. In Pi's `settings.json`, which holds no
Steer registration (Pi discovers the bridges in its `extensions` directories), the
guard blocks only moving `defaultProjectTrust` off `always` while such a project has
no saved decision. A patch hunk out of its context is judged on its lines, and a
`config.toml` one that adds a `hooks`/`enabled = false` switch or removes approval
lines is blocked, since its table is unknown. A deletion of one is blocked, and so
is a shell write, whose block sends the agent to Edit or Write. It also blocks
`config set` of `protection.self`, `branch_reviewer.before_pr` or
`branch_reviewer.before_pr_min_commits`, `remove` or `register` of any guard Steer
ships, and `sleep` or
`wake` other than `sleep list`, with or without the `guard` group word, and every
path in the sleep directory `~/.steer/state/sleep/`. A shell command is split into simple commands, and a path counts only
where its command writes it (an output redirection, an operand of `rm` or `mv`
or a directory holding a protected file, the last operand of `cp`), and a quoted
`>` stays an argument, so reading a protected file is never blocked. A
command behind `bash -c`, an interpreter, `eval` or a variable gets past it. Each guard Steer ships declares its policy in `internal/builtinguard/policy/`,
looked up by id: the label its messages name it by, the command that turns it off,
whether it can sleep and whether its blocks enter the firing audit. Consolidation
stamps a `source: steer` guard's `off_command`, `sleepable` and `audited` into
`STEER_HOOK_META`; the runtime footer of such a guard names its off command, not a
removal, and falls back to `protection.self` on a master that lacks the stamp, and
an `audited: false` guard's footer names no firing and offers no contest. Its block
rows still reach the audit log, where `firingaudit.Audited` and the status firing
counts leave them out. `steer remove` and the dashboard name the same label and
command. A store guard is one file, so self-protection carries its own
shell-word helpers.
`builtinsetting.Settings` (`internal/builtinsetting/`) lists each with its setting
key, and `steer bin install`, a global `hooks rebuild`, and `steer config set` of
that key or the dashboard's write of it (`Setting.Written`) reconcile it in the
harnesses Steer is set up in. `status.ReadBeforePR` reads the before-PR gate
through the same helper as `ReadProtection`, for the dashboard and `HealthOf`,
which names it missing, outdated, not running, or still installed while off
(`builtinIssues`), and stays out of the status JSON's posture. Status reads
`on` only while every set-up harness runs it: it registers the global master,
the master carries the guard (`claude.MasterCovers`), and Codex's approval of it
reads as present; an unreadable approval is not counted as one.
An earlier Steer installed it from its catalog as `source: factory` in either
scope: the global copy is replaced in place by the next reconcile, and
`steer hooks rebuild --scope project` archives a repository's copy only while
status reads the global guard `on` and every harness the rebuild registers is
one it runs in, which `bin install` and status name; team
lock, apply and verify neither install nor remove it.

A sleep (`internal/sleep/`, `steer sleep` and `steer wake` in `cmd/sleep.go`) lets
one guard, or one repository's check.sh, through for one session for 1 to 60
minutes, 5 by default. Only the user sets one: the self-protection guard refuses
the agent's command and its writes, and in Claude Code the band's button runs the
command outside any tool call. Each sleep is one file,
`<state>/sleep/<key of the session ID>/<guard|check>-<key of the target>.json`, where
a key is the first 8 bytes of the SHA-256 of the session ID, the guard's name or the
repository identity, holding the
target, the session and the start and end in milliseconds, so a sleep and a wake each
write one file and need no lock. Its readers are the guard runtime
(`steer_sleeping`), the Stop runner (`sleep.Find`) and the mod; each treats a record
of another version, target or session, one longer than the longest sleep, or a link
in its place as no sleep. A guard Steer ships sleeps only where its policy says it can, and the
self-protection guard never does: the command refuses it, and the runtime ignores a
record for a guard of `source: steer` whose `sleepable` stamp is not `true`.
`steer sleep guard` writes no record, and names the rebuild, while a registered
master of the global scope or of a repository `--repo` names (default: the working
directory's) runs the guard without declaring the runtime's `STEER_SLEEP_VERSION`:
such a master was built before it honored sleeps and would keep blocking. The band
names each repository the offer's blocks came from, and a refusal leaves the offer
open with the error's message on it.
`sleeps.jsonl` beside the records logs each sleep and each early wake, which
`steer sleep list` reads; an expiry writes nothing.

`steer archive list` reads the project hook store, the global hook store and the
project check store. `steer archive restore` selects one entry with
`archive.Select`: `--tier` settles an id that holds more than one tier, and
`--entry` settles a tier that holds more than one entry. `--scope` picks the hook
store, and a project restore also reads the check store. `claude.RestoreArchived`
sends a guard through `InstallManagedHook` with its file, manifest metadata and
fixtures, so the fixtures run again. It sends a rule through `InstallManagedRule`
and a review entry through `InstallAddendum`. `checks.Restore` sends a check
through `checks.Add`, so a check that fails validation stays undeclared. Restore
refuses an id its own tier holds now, because those installers overwrite, and a
guard file that no manifest entry names. The installers refuse an id that another
tier holds. The archive entry stays after a restore, so the artifact reading
still shows the removal.

Target drift includes master registration and instruction text, as well as the
store. Explicit harness flags select targets; without a flag, mutations target
installed hook-registering harnesses, with a Claude Code fallback when none are
found. `cmd.currentRegistrars` supplies the target list to commands and dashboard.

A project store is committed with its master, and a clone carries the harness
registrations only where the author's harness configuration was committed too.
`claude.SyncStore` (`steer hooks sync`) registers the master a store already
holds and rewrites drifted rules sections, writing only the targets that differ
and never the store; it refuses a master whose embedded guard sources differ from
the store's files. `status` reads an installed harness that runs none of a
scope's guards as `detached`, and the SessionStart nudge names it.
The guard master and commit gate have independent registrations. A harness
installed after a mutation receives neither master nor rules until a rebuild, and
a hand edit can remove a rule from a document that received it. A record binds the
manifest text, never the document, so the status snapshot reads each installed
harness's section against the manifest (`claude.TargetRulesPresence`): an
instruction-tier record stays live while its rule is absent from the document the
agent loads.

`internal/tier/` owns the current and legacy tier spellings.
`internal/guardscope/` validates the harness scope of guard-tier records: evidence
eligibility is distinct from installation reach, and a record must name harnesses
with a registered master unless forced. Copilot CLI counts by its global hook file,
and by the Claude Code project hook it runs (`harness.BorrowsProject`) only where
Copilot is installed: that hook records Copilot's work as Copilot's, but a machine
without Copilot has no Copilot work for it to guard. A Codex master whose approval record is
known to be absent counts as unregistered (`guardscope.RunnerUnapproved`): Codex
runs no unapproved hook, while the guard's rule still reaches the agent as text. Instruction-tier registration binds a
`rule_id` and requires `not_mechanizable`, explaining why a check or guard cannot
detect the class. `mine.ValidateArgument` validates the argument's presence;
it cannot establish its soundness. Review-tier registration binds an
`addendum_id` and requires a false-positive class: an entry that suppressed a
defect class would read as success while hiding the defects. A project entry must
be at HEAD with the text the record freezes, because the gate reads project
entries there (`mine.RequireAddendumAtHead`).

## Guard runtime and fixtures

`internal/guard/runtime.py` is embedded by `claude.generateMasterHook`.
Guard sources are compiled into separate module namespaces, preserving their
source and imports. A final bare `main()` statement is dropped before module
initialization, so loading never calls the guard; initialization runs with empty
stdin and discarded output, then the runtime calls each guard with a normalized
payload. A guard that fails to load is skipped and named on stderr, which the Pi
bridge discards. `guard.RequiredImports` supplies the generated runtime's import
contract.

Virtual edits turn MultiEdit hunks and Codex patch file sections into Claude-shaped
Edit/Write calls. A virtual Edit carries removed text as `old_string`; a MultiEdit
hunk also keeps its `replace_all` as sent. A patch section's `old_string` and
`new_string` join its `-` and `+` lines in order across hunks: they are ordered
fragments that may not be contiguous, never search-and-replace operands. A patch
file deletion is an Edit marked `steer_operation: "delete"` with no `old_string`;
the runtime never reads the deleted file. A patch move is that deletion of the
old path, carrying `steer_move_to`, followed by the new path's section. Patch syntax is never presented as a
shell command. Guards run in fixed order
over the virtual edits, and the first objection wins. Reply rendering is specific
to Claude Code, Codex or Pi; guards continue using the shared Claude-shaped input
and block contract. Audit rows add harness, root session, thread and repository
provenance; the repository is the nearest directory holding a `.git` directory
or file, so a worktree names its own root. Runtime tests under `internal/guard/` pin this translation.

A row also identifies what ran and what was attempted. `hook_digest` and
`rule_hash` come from `STEER_HOOK_META`, which consolidation stamps from the
embedded guard source and the manifest entry; `master_build_digest` is the
generated master's own constant. `locators` copies the call identifiers the
payload supplied, by key presence, so an absent identifier is distinguishable
from an empty one; the Pi bridge forwards `toolCallId` and keeps the native call
in `steer_original_call` before it reduces the call to the Claude shape. The
evidence bundle is the payload as it arrived and the virtual edit the guard
objected to. It sits inline under `STEER_EVIDENCE_INLINE_LIMIT` serialized bytes
and otherwise in `steer-audit-payloads/<firing_id>.json`, named by
`evidence_ref`; `evidence_sha256`, `evidence_bytes` and `evidence_complete`
describe either form. Evidence that cannot be retained marks the row incomplete
rather than dropping the firing. Rows an older master wrote carry none of these
fields, so a reader tests presence; coverage starts at the scope's rebuild.

A guard registered with `--once` (manifest `once`, stamped into `STEER_HOOK_META`)
blocks at most once per session and file. Before such a block, the runtime reads
its store's audit log for a row with the same `hook_name`, `session_id`,
`file_path` and `repository`; when one exists, the edit passes and no row is
written. The audit log is therefore also the guard's state: a change to those
fields, or a row removed from the log, changes what a block-once guard lets
through. A call that names no file, such as Bash, shares one key per session and
repository. A payload without a session id never matches, so it always blocks.

While the user's sleep of a guard is live in the payload's session, a call the
guard would block passes, and the runtime appends one row with `enforcement:
"slept"` for it, with the same fields as a block and no `contest_protocol`; the
guards after it still run. `mine.IsBlockRow` is the one reading of a row's
enforcement: the observation loader, the firing audit queue, status's
`telemetry.audit_firings` and the block-once lookup count only block rows, and the
mod counts the slept ones as the commands a sleep let through.
Runtime writes refuse linked audit files, payload directories and sidecar files,
and linked store directories. A project store also refuses a linked parent
`.steer` (or legacy `.claude`); a global store permits the operator's parent link.
Platforms supporting directory-relative opens anchor writes in open directories
and refuse links at open time. Other platforms check paths before writing and
create sidecar temporary files exclusively.

An installed master embeds the runtime it was built with. Its runtime digest stamp
lets readers distinguish current, stale and unknown builds. The master also
carries its own build digest, taken over the generated text with a placeholder in
that constant's place, so a firing names its build without reopening a path a
rebuild can replace underneath it. Consolidation publishes the master through a
temporary file and a rename for the same reason.
`claude.RebuildMaster` regenerates and synchronizes registrations together;
`steer hooks rebuild` exposes it. A runtime must never rebuild itself from a hook.

`internal/guard/fixture/` stores replayable cases at `fixtures/<hook-id>.json`.
Each case has payload, expected result, optional filesystem context and provenance.
The runner copies the guard and master into a temporary store (`guard.Sandbox`) so
synthetic firings cannot enter the live audit log. Individual guards must pass both allow and block
cases. Master positives distinguish interception by the intended guard, shadowing
by an earlier guard, and failure to block. Shadowing leaves integration unverified.

Fixture bindings cover guard digest, fixture digest, rule hash and master digest.
Consolidation clears tested state before rewriting; lifecycle operations rerun
fixtures afterwards and report failures without preventing removal or repair.
`internal/claude/fixtures.go` owns binding and verification integration.

Fixture mining reconstructs candidates from stored diffs; it does not recover a
historical hook payload. A bare `diff_file` resolves in the commit review's diff
directory, then in the branch review store's (`readStoredDiff`, `cmd/fixture.go`), and
each candidate's `source.corpus` names the review whose diff directory holds the
file, by name or by path, and is absent for a path outside them. The git unified-diff parser emits candidates per hunk,
each Edit carrying the hunk's removed lines as `old_string` beside its added lines,
and checks whether required diff content survived truncation. A deleted file becomes
the runtime's path-only delete Edit: its stored content never enters the payload. `gate.ParseFindings` narrows candidates by finding file. Selection and
allow/block labeling remain the author's work.

## Repository checks

`internal/checks/` owns the check tier. A repository declares its checks in
`.steer/checks/manifest.json` and their replayable cases under
`.steer/checks/cases/`; a clone carries the declarations and never the
authorization to run them. A `script` binding names a repository-relative script.
A `go-test` binding is retired: it still loads, so every reader keeps working, but no
executor runs it, each reader names its script replacement, adoption, `check test`,
archive restore and fix registration (`checkscope.Bind`) refuse it, the refresh queue
lists it as `retired-binding`, and `checks.Add` refuses a new one and archives and
replaces an existing one with a script binding of the same id. A fix registered
against a check still declared `go-test` reads absent, with that replacement as its
detail. A passing `check.sh` with one fails integration through the
run's reason, never `Missing`, so no reader prescribes executor wiring for it. The embedded `guide.md`, printed by `steer check guide`, is
the authoring contract the bundled skills defer to.
`checks.Remove` archives the declaration under `.steer/checks/archive/` and drops
it from the manifest; the detector, the cases and the validation history stay
where they are, so the archive keeps only the declaration.

Validation replays a check's cases in temporary trees and appends the result to
`validations.jsonl` under the machine-local evidence root; a validated run is a
receipt. A receipt binds the detector digest, the cases digest and
`ExecutorVersion`, a replay-semantics constant rather than the build version, so
an upgrade does not stale every receipt. A detector is the script and its declared
`inputs`; production code is outside it. A `go-test` declaration has no detector,
so its old receipts read stale. A snapshot
case restores a commit pinned under `refs/steer/snapshots/`, overlays the current
detector and applies a defect patch. Detector overlays and case file writes
stay inside the temporary tree, including through symlinks;
a link that escapes the tree makes the case invalid. An incompatible case, an
unavailable environment or a missing snapshot is an invalid case, never an expected outcome,
and the previous receipt stays as history. `FreshnessOf` reads a receipt as
current or stale; stale is a label, and a stale check keeps running.

Execution happens inside `check.sh`. `steer check exec --all` runs the script
bindings in sequence and appends per-check records to `executions.jsonl`, identified
by the parent's `STEER_CHECK_*` environment (`execution.go`). The hidden
`steer check go-test`, which earlier scaffolds call, prints a notice to replace it
with `go test`, fails while the manifest declares a `go-test` check, and otherwise
runs `go test` with its arguments and exit status; it records nothing. `checks.RunOracle` is that parent
for `check run`, adoption and Stop. It takes a non-waiting per-repository OS
lock, runs `bash check.sh` from the root under one deadline and appends one
aggregate record to `runs.jsonl`. A declared check with no record under the run
ID gets a `not-executed` record (for a `go-test` declaration, one naming its
replacement), and a passing `check.sh` that omitted one is an
integration failure rather than a failed assertion. A zero-exit oracle also fails
integration when a declared check reports a nonpassing result. Records an earlier
Steer's `go-test` executor wrote stay readable, and neither a run nor a status
reading counts one: `RunOracle` skips one under its run ID, and `LatestExecutions`
keeps each check's newest record of its own binding kind without them. A run the lock refused
records `concurrent_with` and executes nothing. `STEER_CHECK_EVIDENCE_DIR`
isolates the execution and run records of adoption; receipts ignore it.

Adoption is an append-only `adoptions.jsonl`, keyed by the exact resolved root,
where the latest event decides. A linked worktree with no event of its own
inherits its main checkout's adoption (`checks.MainCheckout`), and its
`checks.History` includes the main checkout's validation runs; an unadopt in
the worktree withdraws it alone. Every other store stays keyed by the
worktree's own root. `checks.Adopt` needs a current or freshly
replayed receipt for every declared check and an isolated oracle run that passes
with nothing missing. `checks.Stop` is the harness-neutral Stop runner and
`checks.StopHook` its one adapter, because Claude Code and Codex share the payload
fields and reply shape. Pi has no hook commands, so its extension
(`internal/pi/bridge_checks.ts`) writes that payload and reads that reply. It runs
at `agent_before_settle`, after Pi's retries, compaction and queued messages, for a
completed run only, and turns a block into a `steer-check` `custom_message` with
`continue: true`. It acts on a root Stop in an adopted repository only,
blocks a failure once, and yields when the tree, outcome and per-check results
repeat in the same session. A block names each other session, of any harness,
whose Stop run in the same working tree finished within the last hour, because
a whole-tree check cannot attribute a failure to one session's edits. A subagent
shares its parent's session, so that notice cannot name it: `StopHook` reads Claude
Code's `background_tasks` and runs no check for a root Stop while a subagent task
still runs, with a notice to the operator and no run record. Codex sends no such
list, so its root Stop is always checked. While the user's sleep of the
repository's check.sh is live in the session, the turn ends without running it and
the runner records a run with outcome `not-executed`, disposition `slept` and a
notice to the operator; it is not a block, `LatestRuns` skips it and it clears no
retry state. Each run records its disposition and the
working-tree signature it judged. A Stop run also records the payload's
transcript locators by key presence (`transcript_path`, and the turn as Claude
Code's `prompt_id` or Codex's `turn_id`) and `stop_hook_active`; a block records
the reason it sent, whose last line names the run. Neither harness names the
transcript entry a block creates, so that line is the join.
`checks.BlockFollowups` (`followup.go`, printed by `steer check blocks`) reads
those records after each block: the session's next Stop and whether its tree
changed, the next executed run, and for each check that did not pass its next
result and whether its detector changed before the recorded pass. It describes
what followed a block, never whether the block was correct. `steer check
install` registers the runner as its own Stop entry with
`checks.RegisteredHookTimeout()`; commit-gate writers and runner writers each keep
the other's registration. `steer check migrate` imports a personal gate from Claude
Code and Codex Stop hooks alone (`migrationHarnesses`).

## Commit gate and resolver

`internal/gate/` is the review engine; `cc`, `codex` and `pi` adapt it to each
harness's native hook. The gate reviews a commit only when a harness's shell tool
runs it; a commit made by any other tool, such as an MCP or extension tool, is
outside it. Steer reads review outcomes only from those harnesses'
transcripts (`gate/harvests`), so the gate has no channel outside them; ledger rows
an earlier git pre-commit review wrote still read, with `channel: precommit`. Reviewer processes live under
`internal/gate/reviewers/`; prompts and their pinned digests live under `prompts/`.
The review prompt digest is part of reviewer identity. Ledger rows record both a
legacy instrument string and structured identity dimensions.
`steer commit-gate test-reviewer` (`gate.TrialReview`) runs one reviewer over a fixed
sample diff through the same prompt and outcome classification, and writes no ledger
row or chain state. Setup runs it because a resolvable executable does not prove that
the reviewer answers; it proves nothing about hook delivery. The Claude Code and Codex
reviewers run with `--no-session-persistence` and `--ephemeral`, so a review adds no
session to the user's history. They also load none of the
operator's hooks (`--safe-mode`, `--disable hooks`), which in an adopted repository
would run check.sh inside the review. Claude Code gets only file-read tools
(`--tools Read,Grep,Glob`; safe mode also drops MCP servers), and `--restricted` keeps
those reads inside the working directory whatever the operator's or the repository's
permission rules allow. `--restricted` skips every settings file, so the reviewer
passes the user settings' `env` and `apiKeyHelper` back through a private
`--settings` file, which keeps a settings-file sign-in working. Codex runs its commands
in `--sandbox read-only` with the built-in `codex_apps` connectors off
(`--disable apps`) and with `--ignore-user-config`, so no MCP server from the user's
`config.toml` or from a project it trusts starts outside the sandbox. The `auth.json`
login still applies; no `config.toml` setting does, including `model_provider`,
profiles, a credential store that keeps the login elsewhere, and the effort Codex
is not given. An unset model takes the provider's entry in `gate.ReviewerDefaults`,
and an unset effort beside it takes that entry's effort; a configured model keeps
its provider's own effort. agy has no entry and runs its own default.

The agy reviewer (`reviewers/agy.go`) runs under a private `HOME` that the review
removes, holding only a copy of the agy login, Steer's `settings.json` and a
`steer-reviewer` agent, so no hook, plugin, permission rule or conversation of the
operator's applies to a review or outlives it. The prompt goes on stdin as one
stream-json message. agy cuts a longer message near 192,000 bytes without an error,
and the output format is at the prompt's end, so the reviewer states a 160,000-byte
limit (`MaxPromptBytes`); the commit gate and branch review drop diff files to fit it,
and the agent file repeats the format, which both prompts share. The agent drops agy's
default components, which also keeps the checkout's `.agents` hooks from running, and
leaves the model `read_file` and `run_command` under `--sandbox`. agy refuses git in
any pipe or list, and checks each simple command of one against the settings' rules
before the shell unquotes or expands a word, so a flag rule cannot hold against
quoting. `agyAllowedCommands` therefore names commands that write and run nothing
whatever their arguments, and git with arguments that carry no quote, backslash, glob
or brace, which `agyDeniedCommands` can then hold to its read-only flags. The agent
file tells the model these limits. No rule confines a path, so those reads, like Pi's,
reach any file the process can read. In print mode a call that matches a deny rule
returns an error to the model and the turn goes on, so `agyDeniedCommands` also names
commands a review tends to try, such as `find`. A call no rule matches ends the turn
with an empty response, which the run records as empty with the refused command as its
detail.

The Pi reviewer (`reviewers/pi.go`) runs `pi --mode json` with the prompt on stdin
and only Pi's read tools (`--tools read,grep,find,ls`), so it can follow a reference
into an unchanged file but has no shell or edit tool. Those tools read any path the
process can: read-only is not repo-only, and a file outside the checkout that a review
reads reaches the model provider. It saves no
session and discovers no extension, MCP server, skill, prompt template, theme or
context file, and `--no-approve` declines the checkout's `.pi/` configuration. Its
`--system-prompt` and an empty `--append-system-prompt` are private temporary
files, which replace the user's `SYSTEM.md` and `APPEND_SYSTEM.md`. The user's
`auth.json`, `models.json` and `settings.json` still apply, so Pi owns the login and
the provider a `provider/id` model names. These flags are not an OS sandbox. Pi exits zero after an assistant error or abort, and `agent_end` can precede
a retry, so a run is a success only when `agent_settled` arrives unaborted and the
last assistant message stopped with `stop`; a `length` stop is a cut reply that goes
through salvage. Usage sums every assistant message, retried attempts included. On a
non-zero exit the reviewer runs `pi auth check --model … --json --no-refresh` and puts
a not-ready result in the run's detail, because Pi's own message opens a stderr
whose tail is document paths. An unset model runs Pi's own default.

The Copilot CLI reviewer (`reviewers/copilot.go`) runs `copilot -p <prompt>
--output-format json` under a private `COPILOT_HOME` that it removes after the run.
Copilot reads user hooks, plugins, MCP servers, personal instructions, trusted folders
and saved sessions from that home, so a review loads none of the operator's, saves no
session to their history, and treats the checkout as untrusted, which skips the
repository's `.github/hooks/` and the hooks in its `.claude/settings.json`. The run
does not inherit `COPILOT_ALLOW_ALL`, which would trust the checkout, a
`GITHUB_COPILOT_PROMPT_MODE_*` variable, which opts a prompt-mode session into the
checkout's hooks, MCP servers or extensions, or the operator's
`COPILOT_CUSTOM_INSTRUCTIONS_DIRS` and `COPILOT_SKILLS_DIRS`. `--sync-session=off`
keeps the review out of the account's synced session history.
`--no-custom-instructions` drops the checkout's `AGENTS.md`, `CLAUDE.md` and similar
files, and `--disable-builtin-mcps` the GitHub MCP server.
`--available-tools=view,glob,grep` lets the model see only Copilot's read tools: its
other built-in tools include subagents (`task`), skills, workflows and SQL, which no
permission kind covers. `--deny-tool` also denies `shell`, `write`, `memory` and
`url`. The login
comes from the system credential store or from `COPILOT_GITHUB_TOKEN`, `GH_TOKEN` or
`GITHUB_TOKEN`; a login stored as plain text in the operator's own Copilot home is
not read. Copilot reads piped stdin as context, not as the task, so the prompt is
`-p`'s argument (`Provider.PromptOnArgv`). A run is a success when its `result` event
reports exit code 0 and no `session.error` came before it; the reply is the last
`assistant.message` with content and no `agentId`, since a message that only requests
tools has none and a subagent's carries one. A failed run's detail names the first
`Error:` line of stderr, which in an untrusted checkout follows a warning that the
checkout's hooks were skipped.
The stream carries no session token totals, so usage comes from the `--usage-output-file` the
run writes inside its home, summed over every model the session called. An unset
model runs Copilot's own choice, which the run records as its response model.

The `openai-compatible` provider (`reviewers/chatapi.go`) runs no process. With
`reviewer.api.tools` off (the default) it sends the rendered prompt in one
`POST {base_url}/chat/completions` and reads no file, so the prompt is its whole
review input. With `auto` or `required` it is a `gate.ViewReviewer`: the panel builds
one `CommitView` per round from the round's `DiffSpec`, and the reviewer runs a tool
loop whose `read_file`, `grep` and `list_files` (`reviewers/viewtools.go`) read that
view, so a file reads as the commit lands it: the working copy where the command
stages it, the index blob everywhere else, so an unstaged edit the commit leaves out
is never what a tool returns. The CLI reviewers read the disk, so on a review of the
index the engine adds an `<unstaged-paths>` section to their prompt alone
(`gate.UnstagedNote`): the tracked paths whose working copy differs from the index the
diff read, capped at `maxUnstagedPaths` with the rest counted. The loop's call, turn and byte caps hold inside the review
timeout; an assistant turn goes back with the `reasoning` and `reasoning_details` the
endpoint sent, because a reasoning model can answer empty without them. Past the caps one request without tools asks for the review, and a reply that
still calls tools is `tool_budget`. Under `auto` a first-request 4xx that names tools
repeats the request once without them; under `required` it fails the run. Each run's
tool use (the mode that ran, calls, refusals, bytes, files read) goes on its
`reviewer_runs` entry as `tools`, and the instrument records a mode other than off
as `tools`. Every review row, for any reviewer, lists each run's outcome and wall-clock
milliseconds as `reviewer_runs` and the round's as `review_elapsed_ms`, which runs
from building the context block and prompt to the last run's return; reading the diff
and the addendum comes before it. A run's entry also carries the `usage` its provider
reported, normalized by `gate.TokenUsage` (input including the cached part, output
including reasoning, and `cost_usd` only where the provider states one, which today
is Claude Code); each reviewer adapter decodes its own reply's counts, and the Codex
reviewer runs `codex exec --json` to receive them. The API reviewer has no default model. `CheckBaseURL`
accepts plain http only for a host its text places on this machine, a private network
or a tailnet, and resolves no name. `Resolve` refuses the provider
without a base URL or a model; the key is read at review time, so a missing key is a
`no_key` run outcome in the ledger rather than a gate that fails open with no row.
The key comes from the variable `reviewer.api.key_env` names, when it is non-empty
in the gate's own process, and otherwise from `~/.steer/credentials/reviewer-api-key`
(`internal/apikey/`), which the reader refuses when it is a symlink, another user's,
or readable by others. `config.json` holds no key field: `config.Save` writes it
readable by every user. Only a `stop` finish reaches `Classify` with a response, so
salvage never reads a reply cut at the output limit (`truncated`). The adapter
removes the key from every detail before the cut that bounds it. The instrument
records the base URL's host as `endpoint`, and each row counts the models the
endpoint reported as `reviewer_response_models`, because a router can answer one
configured name with another model.

The stock review prompt is embedded and fixed; the review addendum is the
operator-writable addition to it (`internal/gate/addendum.go`). Each request
loads global entries from disk and project entries from the repository's HEAD —
never the index or working tree, so a commit cannot change its own review. The
entries render into the template's context slot, leaving the prompt digest
unchanged. The addendum's digest joins the instrument string as
`<prompt>+<addendum>` inside the digest segment, because a fifth segment is read
as effort, and rides `instrument_fields` as `addendum_digest`. An absent addendum
reads as known and empty.

Reviewed rules load with the addendum, from the same two places. A commit gets
only the rules whose paths match its changed paths, in a `<reviewed-rules>` block
in the same slot; the block's own preamble tells the reviewer that a clear
violation is a SUBSTANTIVE finding even when the code runs, and to name the rule
as `<scope>:<id>` on a `RULE:` line after FAILS WHEN, which the four-line parsers
pass over. Rules match the changed paths with renames split (`RuleMatchFiles`),
so a file moved out of a rule's directory still reaches the rule, and a prose-only
commit that any rule reaches is reviewed, not skipped.
The addendum digest covers every configured rule, not the matched subset, so
commits under one configuration share one instrument. A reviewed round's row
carries `reviewed_rules_applied` (`<scope>:<id>`, from its `changed_paths`) and
`rule_findings` (per `<scope>:<id>`, per severity).

`gate.Load` resolves defaults, `~/.steer/config.json`, then environment overrides;
command flags override those values. `internal/settings/` shares setting metadata
and mutation previews between CLI and TUI. The observation scorer reports
identity provenance without grading efficacy from it.

Engine timeout and harness hook timeout are separately stored. Registration gives
the hook the review timeout plus a margin; changing settings alone does not update
an existing harness timeout. Native installation couples review and resolver
registration. Guard registration remains separate.

Codex's adapter rejects commits with ambiguous repository selection when its hook
payload lacks a workdir. An absolute repository selection in command text resolves
that ambiguity (`internal/gate/codex/ambiguity.go`). Codex thread identity keys the
review chain while root session identity remains evidence provenance. Review text
is delivered in `additionalContext`; the denial reason supplies a short notice.
Pi's bridge supplies its execution cwd and session metadata directly.

The native adapters share one pre-review refusal, `cc.PreflightDeny`, called before
the engine so a refusal starts no reviewer, consumes no firing and leaves a pending
chain intact. It refuses a command whose shell form is ambiguous; a git call on or
before the commit with `--git-dir`, `--work-tree`, `--bare` or an `env` directory
change (`cc/syntax.go`, `gitLocationOption`), because those options do not reach
the gate's own git calls; a command that
sets a `GIT_*` variable outside the identity, date and editor allowlist on or before
its commit (`cc/syntax.go`, `gitEnvironment`), because the gate's own git calls read
the hook's environment and would review the default index, repository and work tree
instead of the ones the variable selects; a command that
runs a step before git commits that could change the tree, because the gate read
the tree before the command started (the allowlist and the scratch-directory
redirect rule are in `cc/syntax.go`, `stepBeforeCommit`); a commit whose own
output redirect writes outside a scratch directory, because the shell opens that
file before git reads the tree (`commitRedirect`); a command that runs a step
beside its commit, either a background job that starts before the commit ends or
a member of the commit's pipeline that is not a read-only filter
(`concurrentStep`); a commit that
selects its own paths (pathspecs, `--only`, `--include`), whose landed tree is
neither the index nor the working tree the gate reads; an add before the commit with
an operand the shell expands (an unquoted glob, brace or leading `~`,
`expandedAddOperand`), because git reads the unexpanded word as its own pathspec and
the gate cannot tell which files the add stages; a forced add before the commit whose
paths the gate cannot read, such as one run in another directory or reading
`--pathspec-from-file` (`unresolvedForcedAdd`), because a forced add stages ignored
files and an unread one would put every ignored file in the review; and a bundled
`git add ... && git commit` while a file holds both staged and unstaged edits: that
form is reviewed from the working tree (`cc.DiffSpecFor`), which would show the
reviewers edits the commit does not carry.

A Claude Code or Codex session whose commit gate is registered learns the accepted form before its
first commit: `cc.CommitShapeGuidance` rides `additionalContext` at SessionStart
(`report cadence`) and at SubagentStart (`commit-gate subagent-start`), because a
subagent does not inherit the session's SessionStart context. It never reaches
`systemMessage`, and elsewhere both entry points print nothing. Each command the
guidance quotes passes `PreflightDeny`. Codex adds an absolute repository selector
with `git -C` because nested tool payloads can omit the shell working directory.
Pi's gate extension puts `pi.CommitGuidance` in a `steer-commit-gate` system-prompt
section at `before_agent_start`.

Pi runs the `tool_call` handlers of every call in one assistant message before it
runs any of them, then runs them at the same time; a codemode script's nested calls
can also run at the same time. A review there could judge an index that a sibling
`git add` changes before the commit runs. So the Pi extension sends the commit's
siblings (`steer_batch`, read from the session) or its `parent_tool_call_id`, and
`gatepi.Run` refuses before review a nested commit or one whose message also calls
a tool other than Pi's own `read`, `grep`, `find` and `ls`. An extension can
register a tool under one of those names, so the extension also sends which
siblings are Pi's shipped tool (`shipped`, from `pi.getAllTools()` `sourceInfo`).

Every decision that does not block carries a receipt to both the agent's context
and the operator (`internal/gate/receipt.go`); no path lets a commit through
silently, because absent agent-facing text is indistinguishable from an absent
gate. Claude Code carries it beside an `allow`, so a clean review keeps its
auto-approval; the other adapters carry it without a decision. Both copies carry
one sentence. The agent's copy identifies the commit by repository, subject,
firing and diff digest — the hook runs before a commit hash exists; the
operator's names the repository and subject. Neither quotes a placeholder subject
(`gate.PlaceholderSubject`). A skipped commit (prose only, binary
content only, or an empty raw diff) gets a receipt that names the reason
and rules nothing; only a repository git cannot read stays silent. The binary skip
(`IsBinaryOnly`) reads the raw diff the reviewers would get: every stanza must be a
content change to an existing binary at an unchanged path and mode, every changed
path must appear, the untracked part must be complete, and no external diff command
may be configured. It covers the visible diff only: a change git hides from both the
path list and the diff is not seen.

`internal/gate/resolve/` joins adjudication rows to harness-neutral `LedgerMsg`
values supplied by each adapter's harvest. The join uses thread id when present,
otherwise session id. Claude Code's harvest reads root assistant replies under
the session key and `subagents/agent-<id>.jsonl` sidechain replies under the child
key, requiring the entry's `agentId` to match the filename. Child replies include
text blocks and `SubagentHandback` tool calls' `input.message` reports; each is
harvested separately under the original transcript timestamp. Parent history,
sibling entries and return notifications do not supply child adjudications.
`cc.ReadLedgers` remains the root-only reader used by the Stop backstop;
`cc.ReadAgentLedgers` is the child reader the harvest and the SubagentStop backstop share.
After upgrading, `steer commit-gate backfill --reresolve` previews recovery of
previously missed child ledgers; adding `--apply` writes those links.
The gate gives each chain an ID (`ChainState.ChainID`),
stamps it as `chain_id` on the chain's rows and renders it into the ledger header;
a header ID joins only the chain carrying it, across sessions and past the chain
bound. A chain started before IDs keeps none until it ends. Without an ID, a chain
ledger landing after the next chain started is claimed only by the subject in its
header, and only when exactly one chain of that
thread that was handed findings carries the subject on any of its rows; a row
with no thread never takes that path. A chain whose rows carry only an adapter's
placeholder subject (`gate.PlaceholderSubject`) has no subject to contradict: for
a row with a thread, a header naming no other chain handed findings takes the
chain bound. A miss records why in `ledger_miss` (the
`Miss*` constants in `resolve.go`); a recheck refreshes it and a link removes it.
`steer commit-gate backfill` previews; `--apply` rewrites the
local host shard with backup (the ten newest are kept). A run holds `backfill.lock`
from before its read through its write, and a second run stands down. `Ledger.Log`
and the rewrite share `gate.LockLog`, a short lock on `<shard>.lock`, so an append
waits out the swap instead of landing on the unlinked inode, and a row appended
during a harvest is carried through. Both are OS locks, which a dead holder releases.
The wait is bounded so a commit never stalls: a `Log` that outlasts it appends anyway,
notes that in `gate_errors`. A rewrite links its backup to the shard it is about to
replace, reads through a file it keeps open and, after the rename and still under the
lock, appends to the new shard whatever whole lines reached the replaced one past its
read (an append still landing can show only its first bytes, which stay behind); if that
append fails, the rows stay in the backup when it is a hard link (a copied backup gets
them appended if they could be read), and that run prunes no backups. A backup never
writes over an existing file.
A `Log` that finds its shard replaced waits for the lock again, then takes
`gate.LockSwap` (`<shard>.swap.lock`), which a rewrite holds only from its rename
through its carry, and writes the row only if the current shard lacks its random
`row_id`, which a rewrite keeps when it stamps the row. That wait has its own bound,
since no holder keeps it across a whole rewrite; if it runs out mid-carry, the row
lands twice. A writer that never takes the lock (a binary from
before it existed) loses a row it writes after the rewrite has measured the replaced
file for its carry.
`--rejoin` re-judges the links the resolver made (a row with
`ledger_ts`; a hook-time capture has none) under the current rules, and keeps a
link with no ledger left to read. Stop hooks run
the resolver; Codex also registers SubagentStop, and Pi's gate bridge runs it at
`agent_before_settle`, detached for a run that did not complete, and at
`agent_settled` for an aborted run, which Pi settles without that boundary.
Pending rows have a grace
period before they count as missing evidence. The hooks' `--if-due` form harvests
again only when a row was written or a miss deadline passed since the last applied
scan (recorded in `backfill.scanned`), or after `rescanAfter`; a run without it,
including the dashboard's, always harvests.

A reviewed round with findings blocks the commit (a `deny` row) unless
`gate.NitpickOnlyRound` holds: at least one complete finding, every complete finding
rated NITPICK, no review that reached the composed review without a complete finding
(`OffFormatReviews`), and no review naming BLOCKING or SUBSTANTIVE as a word anywhere.
Such a round, at any firing below the cap, writes a `nitpick` row (`gate.PhaseNitpick`)
carrying what a deny row carries, saves no chain state, and hands the reviews to the
agent as `ContextOnly` text under `prompts/nitpick.md`, which applies the deny and cap
templates' repair policy and asks for the sequence's ledger now. That policy is one
file, `prompts/adjudication.md` (`gate.AdjudicationPolicy`), which the three templates
fill in, nitpick and cap indented inside their numbered item; a branch review hands
the agent the same text. The round ends the
sequence: it does not count toward `MaxFirings`, and the next commit starts a new one.
`MaxFirings` is the `reviewer.rounds` setting, 1 to `gate.MaxFiringsLimit`. The engine
reads the limit on each commit, so every review row records the value in force for its
own round as `max_firings`; a row without the field predates it.
Without the stale-index notice it writes a cleared record ending `nitpick`. The review
prompt does not say which levels block. Readers treat a `nitpick` row like a `cap` row
with findings: it owes its own terminal ledger section, anchored at its own timestamp;
at firing 1 it opens a chain (`chainIDs`, `mine.chainOpeningPhases`); and it is that
chain's `Terminal`.

The commit after the last blocking round is never blocked. `reviewer.final_review`
(`Config.FinalReview`, off by default) decides whether a panel reads it. On, the panel
runs and writes a `cap` row. Off, no panel runs: the engine writes a `skip-cap` row,
which is in `NonReviewPhases`, tells the agent and the operator that the diff was not
reviewed, and writes a cleared record ending `cap-unreviewed`. Where only the commit
message changed, the receipt says the reviewers already read the diff, and the record
ends `cap`. Under `final_say` `reviewer`, the rulings on earlier findings run either way,
so the receipt names the findings still open. The release row of a sequence with no
final review has no terminal round.

`reviewer.final_say` (`Config.FinalSay`) names who decides when the author and the
reviewer disagree. Under `author`, the default, an unchanged retry ends the sequence.
Under `reviewer` (`decides.go`) a deny gives each complete finding a chain ID,
`R<round>-<n>`, and `ChainState.Findings` holds the BLOCKING and SUBSTANTIVE ones, so
no later round matches findings by their text. The author answers one by a fix or by
`steer commit-gate refuse`, which writes `refusals/<chain>/<finding>.json` in the state
directory. The hook reads that file on the retry and never a transcript, so the channel
is the same for every harness. On the retry:

- A refused finding gets a reviewer call of its own (`prompts/dispute.md`), which the
  findings refused together share; it rules on each ID alone. It reads the user's prompts from the task file; a Copilot CLI ruling has none, because Steer
  does not read that transcript. A
  withdrawn finding leaves the chain; one that stands becomes `Final`, and
  `gate.Refuse` rejects a second refusal.
- On a changed diff, one call (`prompts/fixed.md`) says which unrefused findings are
  fixed, and the panel reviews the diff beside these calls. The panel's context block
  names the withdrawn, refused and final findings, so it does not raise them again.
- On an unchanged diff no panel runs. An unanswered finding blocks without a reviewer
  call and spends one of `MaxFirings` (`ChainState.Holds`).
- A call that fails or gives no decision stops its findings from blocking, and the
  operator receipt says so. A finding that an answered call leaves out, or a refusal
  that waits for a slot past half the timeout, stays open and can be refused again.
- A new commit message counts as a change, because a finding can be about the message.
- A diff that a held finding blocked while no panel run answered is `Unread`: the next
  retry reviews it, changed or not.
- A commit the gate skips, such as one of prose alone, leaves the round open. The
  state file stays until the next review ends, so an interrupted retry keeps it.
  Such a round waits `openFindingsLife` for its retry, not `StaleAfter`.

Each retry's verdicts go to a `ruling` row (`gate.PhaseRuling`), which is in
`NonReviewPhases`; a round still has one `retry` row, written when its diff changes or
its sequence ends. A deny with no finding to track, such as one whose reviews are off
format, follows the `author` path.

When the gate lets through the commit of a sequence that blocked, or a NITPICK-only
round hands the agent findings, `Engine.release` writes a `chain-end` row
(`gate.PhaseChainEnd`). It names the header line the agent was told to copy, the
blocking rounds (zero when a first round was NITPICK-only), the terminal round when
the cap's final review or a NITPICK-only round handed the agent findings, and the
PreToolUse turn (`prompt_id` on Claude Code,
`turn_id` on Codex and Pi) with a presence flag. Pi has no turn ID of its own: its gate
bridge sends the session entry ID of the newest user message on the active branch. It records gate release, not git success.
The phase is in `NonReviewPhases`, so chains, mining and the resolver skip it. At a
root Stop, the same `commit-gate backfill` hook first runs `internal/gate/stophook/`.
It streams the local log once for release rows of this session's root thread, the
Stop's turn and its transcript. It reads the ledger text blocks the resolver's own
harvest reads (`cc.ReadLedgers`, `codex.ReadRollout`, `pi.ReadLedgers` on the active
branch) under this session's key, so a
ledger split across text blocks does not count, with `last_assistant_message` as a
separate candidate. It applies no time window: a ledger written more than the
resolver's chain span after its deny satisfies the Stop and still misses. A
torn last line, an unparsable ledger line or an undated ledger makes the read
incomplete; a torn log line fails open when it is the last or names a release or
this session. A sequence is answered when one `ChainBlocks` block carries its ID and a
verdict bullet in each required round section. Otherwise, when `stop_hook_active` is
explicitly false, the Stop is refused once, naming each missing header and its
sections. Every read doubt fails open, and a release or Stop with no turn ID gets an
operator notice.

A subagent's releases carry its thread in `release_thread`, and the root Stop owes
none of them. At a SubagentStop (Claude Code and Codex; Claude Code's resolver hook is
registered on both events, as Codex's is) the backstop owes every release of that
`agent_id` in the session, whatever turn wrote it, because a background subagent can
release after the root turn that started it has stopped. It reads only the
subagent's own transcript at `agent_transcript_path`, and only when that file is the
one the harvest keys by the agent: `subagents/agent-<id>.jsonl` through
`cc.ReadAgentLedgers` (hand-back reports included), or a Codex rollout whose
`session_meta` names that thread. A ledger the root writes for a subagent's sequence
does not count, because the resolver joins a child's rows only to ledgers under the
child's key. `stop_hook_active` bounds the refusal to one per continuation; a
subagent resumed later is asked again for a ledger still missing. A Pi subagent is a
Pi process of its own, whose settle is a root Stop. The check does not depend on `--if-due`, the resolver lock or
`backfill.scanned`; after it the ordinary resolver runs, narrating on stderr. A
ledger found only in the payload satisfies the check and creates no resolver link.
Pi has no Stop hook: at `agent_before_settle` for a completed run, its gate bridge sends
the backfill command a Stop payload and turns a block into a `steer-ledger-backstop`
custom message with `continue: true`, as the check runner does. It sets
`stop_hook_active` when the active branch already holds that message since the turn's
user message, so the session itself bounds the refusal to one per turn.

While a round's reviewers run, the engine keeps a live review file at
`<state>/commit-review/live/<session>/<actor>-<repo hash>.json` (`internal/gate/live.go`):
written when the round starts, rewritten at each run's return and on a beat every two
seconds, and ended with the phase of the row the round wrote and each well-formed
finding's severity, file and bounded claim. It is a view for a reader that draws the
review: no decision reads it, a write that fails is dropped without a note, and a
request with no session keeps none. A reader tells a dead gate from a running one by
the beat, never by the process id. The retry that answers a held round removes the
file; one that puts the round back unanswered keeps it. Each new round prunes files
older than `StaleAfter`. The bundled Claude Code mod is its reader
(`hooks/mod/review.ts`), which resolves the directory as `statestore.Resolve` does.

Each row's transcript prefix is stored once per session under `prefixes/`: the
session file grows by appended gzip members, and a row names its slice with
`prefix_lines` and `prefix_sha`. Read it through `gate.ReadPrefix`, which also
resolves rows written before the merge; `scripts/merge-prefixes.py` converts a
machine's older per-firing files. Every harness adapter stamps the same author fields
(`task`, `task_turns` and the per-session file under `tasks/` through
`Ledger.TaskFields`); Codex and Pi read their human turns through their transcript
adapters, and Pi's drop the body of a `/skill:` command Pi resolved, keeping the
arguments typed after it.

### Branch review

`steer review branch` (`cli/cmd/review.go`, `internal/branchreview/`) reviews a
branch's net change, from the merge base of its base branch to HEAD, before a pull
request opens. No hook runs it, and the review blocks nothing; the opt-in before-PR
review gate (below) denies `gh pr create` until one covers HEAD. The
`steer-review` skill runs it, rules on each finding and records the rulings.

It shares the gate's pieces and none of its chain. `gate.GetBranchDiff` runs the
commit diff plan over two commit IDs with its own budget (`MaxBranchDiffChars`) and
its own budget notes, which send the reviewer to read a dropped file rather than
forbid findings about it. `gate.FitBranchPrompt` renders the diff again under a smaller
budget when the prompt is over the reviewer's `PromptLimiter` limit.
`prompts/branch-review.md` has its own pinned digest and rows carry
`gate.BranchInstrumentSuffix`; it attaches no `BuildContext` callers, because a CLI reviewer, or an API reviewer with `reviewer.api.tools` on, can read the
repository at HEAD with its own tools. An API reviewer with tools off reads only the
diff, and the command warns that it does; one in `auto` falls back to the diff alone
when the endpoint refuses tools, as for a commit. A provider that takes its prompt on
argv (`Provider.PromptOnArgv`: Copilot CLI) is refused. The panel is the commit
gate's `Panel`, configured by `settings.BranchConfig`: the `branch_reviewer.*` keys
inherit `reviewer.*` (a different provider drops the inherited model and effort),
with their own runs, timeout and API tool-loop caps. A CLI reviewer's effort defaults
to `high`; an API reviewer's keeps the inherited one, since an endpoint may refuse
`reasoning_effort`.

Tracked edits that HEAD does not hold, in the index or the working tree, stop the
review unless `--allow-dirty` names them to the reviewer (up to 20, the rest
counted), since CLI reviewers read
the disk and an API reviewer reads the index. Rows live in
`~/.steer/state/branch-review/` (`reviews.<host>.jsonl`, `rulings.<host>.jsonl`,
`diffs/`), apart from the commit-review ledger, and the component is not in
`statestore.Components`: it has no legacy corpus. No resolver reads it, and
`mine.LoadRows` stays the commit ledger alone. `mine.LoadReviewRows` adds each review
row to the commit rows for the readers that find candidates, and `mine.LoadBranchChains`
returns the reviews alone, the units of the `branch-findings` corpus
([interventions](#interventions-and-observations)). `BuildChains` makes each
review a reviewer answered a one-row chain keyed `branch:<review_id>`
(`Chain.Channel` is `branch`); a skipped or ungated review is a non-review phase and
makes none. The store is read from `mine.BranchReviewDirFor` beside the commit-review state
directory; a named `--ledger` reads none. The newest ruling receipt of a review turns
its rulings into the row's concerns, joined `ruling`, which the cross-chain dedup
skips. An unruled review with findings is pending for `mine.BranchRulingGrace` and
missed after it, counted from the end of the review; one with unparsed replies is
missed at once. `mine findings` reads through it and marks a branch chain
`channel=branch`; each decided class's incidence line counts the chains its score
reads. `mine.coversChannel` is the one channel rule: a `branch-findings` class decides
branch findings alone, and a `review-findings` class decides both channels. In
`--undecided`, `mine.ChainCoverage` hides a branch finding that a rejected class, an
active `branch-findings` class, an active `review-findings` class from before its
split (`mine.SplitTS`), or one whose scope does not hold the chain matches. One an
active `review-findings` class matches at or after the split, on a chain its scope
holds, stays shown, marked `[caught-after=<id>]`, whatever other class covers it:
that class's score reads commit chains alone, so the finding is evidence about that
fix, not a new candidate. `forgetRead` reads the chains a retiring class could cover,
the branch reviews alone for a `branch-findings` class. `cadence.Refresh` counts the
review pointer's `undecided_chains` and the review corpus row over the commit chains
and `EvidenceSet.BranchChains` under the same coverage, so a caught-after finding
keeps its chain undecided. A review that runs pins both ends as `refs/branch-review/<sha>`,
best effort: a skipped review pins nothing, and a failed `update-ref` is not
reported. A ruling receipt
(`steer review rule`) needs one ruling per defect, with each finding, numbered across
the panel, in exactly one: a ruling names several findings by `indices` when reviewers
report one defect, so the receipt, its counts and the concerns `mine` reads from it
hold that defect once. A receipt from before `indices` loads its `index` as a list of
one. The receipt
stamps the HEAD at ruling time, so `head_advanced` (HEAD descends from the reviewed
head) is observed rather than reported by the agent. A review with a reply to rule
prints `gate.AdjudicationPolicy` beside its findings, and `--json` carries it as
`adjudication`, so the `steer-review` skill rules under the commit gate's policy
rather than its own copy of it.
`steer review covered` (`branchreview.Covered`) reads, without a reviewer, whether
HEAD needs a branch review before a pull request: not while
`branch_reviewer.before_pr` is off, while base..HEAD holds fewer commits than
`branch_reviewer.before_pr_min_commits`, or when `branchreview.Covers` finds a
receipt ruled at HEAD or at HEAD's tree, or a review of HEAD that leaves nothing to
rule (clean, a skip, or findings with an unparsed reply). The review must have read
from the queried merge base itself, never an older one, and a `head_elsewhere` receipt or an
ungated review never covers.
The before-PR review gate (`internal/beforepr/`, id `steer-before-pr-review`) is a
guard Steer ships through `internal/builtinguard/`, installed in the global store
while `settings.BeforePROn` holds. Its Python source is a prefilter: a Bash command
holding the words `gh`, `pr` and `create` or `new`, and a
`mcp__*__create_pull_request` call, which reaches it only where the master's
matcher passes every tool (Claude Code's `.*`; Codex's `Bash|apply_patch` does
not), go on stdin to `~/.steer/bin/steer review before-pr`, and every other call
starts no process. That hidden command reads the call through `beforepr.Decide`:
`shellsyntax.Parse` finds each `gh pr create` (or `gh pr new`) call, the
directory its `cd` and `pushd` calls leave it in (`Program.WorkDir`), and a
`GH_REPO` its prefix or an earlier `export` sets (`Program.Sets`), and the
answer is the covered query `steer review covered` gives (`coverageIn`,
`cli/cmd/review.go`), against `--base`/`-B` or the branch's `gh-merge-base`
setting, as `origin/<base>` where this checkout tracks that branch. It denies on
every attempt when the answer is `needed`, naming the base the review must read
from, and allows when the executable is missing, gives no block reply within the
guard's three seconds, the command does not parse, the directory or a flag the
gate reads needs expansion, or the pull request names another repository
(`-R`/`--repo`, `GH_REPO`, an MCP owner and repository other than origin's, a
fork's `owner:branch` head), another head than the checked-out branch, or
`--dry-run`. Its policy is sleepable and unaudited.

## Transcripts and session evidence

`internal/transcript/` defines Session, Event and Adapter. A root session is one
unit; subagent threads carry provenance. Consumers read normalized events and the
`Shell` flag rather than interpreting harness tool names. Adapters own discovery,
streaming, loss counts and the fields the classifier sees.

Codex joins subagent rollouts to their root and drops replayed parent history.
Discovery adds a selected child's root rollout when the window passed over it, found
by the thread id in its file name and confirmed by its header.
Tagged user messages are primary human turns, with legacy event-message fallback.
For code-mode `exec`, the Codex adapter extracts static shell command literals
and unwraps printed tool-result objects before classification. Batched commands
share the outer call's attribution; dynamically constructed commands stay unknown.
Polled shell results retain their originating command through the returned process
session id. Completion clears that binding; unknown processes and code-mode batches
mixing polls with other operations retain no inferred origin.
A headless run's user turns (Claude Code `entrypoint: sdk-cli`, a `codex exec`
rollout) are `Meta`: a program wrote them, such as a reviewer prompt or an agent
consulting another agent. Copilot CLI marks a subagent's prompt and Stop feedback
but no headless `copilot -p` prompt, which reads as typed. Claude Code's two interrupt markers are `Meta` too, and
carry `Event.Interrupt`: `turn` for a stopped turn, `tool_use` for a declined tool
call. Codex, Pi and Copilot CLI set no `Interrupt`; `ReplayDigest` hashes the field only when
it is set, so their instruments do not move with it.
Pi session files are trees: the adapter emits only the active leaf's ancestry,
retains history across model-context compaction, and excludes user-run shell
commands. Forked history is deduplicated against the parent when it is available.
Copilot CLI writes a subagent's events into its root's `events.jsonl` under the
subagent's `agentId`, so each file is one root session and that id is the thread.
Adapter behavior tests cover these rules; fixture replay separately pins each
adapter's declared `Instrument` digest.

`internal/report/scope.go` owns transcript selection for every scan: all projects,
the working directory, or one checkout. `Scope.Filter` builds the `transcript.Filter`
and `Filter.Selector` applies it inside each adapter's `Discover`, so a report and the
session corpus never select different sessions. A repository scope resolves a
session's launch directory through `checks.RepoRootOf` then `checks.RepoIdentity` and
compares canonical roots exactly, which excludes a sibling worktree, a nested
repository and a submodule under the selected checkout. An adapter reads the launch
directory at discovery, before the time window applies: Codex and Pi take it from the
header, Copilot CLI from its `session.start` event, and Claude Code reads the first entry of the file because its directory name
is munged.

`internal/report/scan.go` owns the shared friction classifier. `command.go`
distinguishes executed programs from source-printing commands and extracts causal
failure keys, including traceback exception lines. The correction matcher removes
`<pasted_content>` blocks first, because pasted text is not what the person said.
It reads no turn that invokes the steer skill (`/steer`, `$steer:steer` and their
bare forms): the whole turn is the skill's input.
Parser identity includes these rules. Session snapshots stamp parser plus adapter identity, so readers can show
which pipeline produced their evidence.

`steer report` stores the whole report, every occurrence of every cluster, as
`report.json` in the steer-report state directory under a content-derived
`report_id`, and prints the first page of an index: coverage, a summary per signal
and per instruction document, and one row per cluster of each signal whose
`signalList.inIndex` is set: corrections, rejections, after-interrupt messages,
repeated wording and correction candidates.
`steer report show` reads the stored report and never scans: later index pages, one
signal's clusters filtered by `--match`, or the occurrences and directives of named
items. Each output is one page within a byte bound and holds at least one row, so
paging drops no evidence; `show` refuses a `--report` id that a later scan replaced.
The refresh queue reads neither the stored report nor the transcripts: its
transcript candidate comes from session snapshots (see below).

Four report-only readings live in the `Scanner`, not the `Classifier`, because
they need more than one event: session snapshots and fix scores never carry them,
and `ParserInstrument` does not cover them. `after_interrupt` takes the next real
message after a `turn` interrupt in the same session and thread, unless a
correction pattern matches it; then the correction carries `after_interrupt`.
`repeated_wording` counts a root-thread human turn's typed text, whole after
whitespace normalization, across sessions; it groups identical sends to several
sessions into heuristic send groups. A correction occurrence carries the previous
and the first human text observed in its session and thread within the scan as
details-only context, which no key, count or `--match` reads. All skip Meta turns
and the harness wrappers the correction matcher skips; context text keeps a paste-only turn as a placeholder.

`correction_candidates` (`candidates.go`) is the fourth: a root-thread typed turn that
the embedded word-score list `correction_list.json` flags and no correction pattern
matched. An author with no data and no knowledge of any user wrote the weights, and the
list flags a turn at a score above zero. The bias alone was set on data, to flag about a
tenth of one developer's turns. On those turns the patterns measured about 5% recall and
35% precision, the list about 54% and 38%; no other person's turns have tested it. The steer-report reader can reject a false flag but never
sees a missed correction, so the list widens what it reads and moves no count. A turn's score reads its typed text and the last three root-thread tool names
since the previous typed turn; a Meta or paste-only turn leaves that window open. The
occurrence carries the score, clusters rank by their highest score, and the report's
`correction_list` stamp is a digest of the list, so a list change shows in the report
without moving `ParserInstrument`. `testdata/correction_list_golden.py` regenerates
the scoring expectations from a reference implementation.

`internal/sessions/` persists `sessions.<host>.jsonl`. A session's row keeps one
contribution per transcript file (`Sources`), and its bounds and signals derive from
them. The look-back window selects files by modification time, and a selected file is
read whole. Refresh replaces only what a cleanly reread file contributed, so a file the
build did not reach, or one that has disappeared, keeps its contribution. A row stored
before sources were recorded stays whole as one legacy contribution.
Refresh holds a per-host operating-system lock from loading the shard through
scanning, merging and publication; each save publishes from a unique temporary file.
`steer report refresh` writes snapshots; status and dashboard read them.
`internal/evidence/` gathers review rows, session snapshots and guard firings into
one `mine.EvidenceSet` shared by cadence, status and intervention commands.

## Interventions and observations

`internal/gate/mine/registry.go` routes review-findings to chain units,
branch-findings to branch units and transcript-friction to root-session units.
`ScoreWith` dispatches to the registered engine. Unsupported corpus/unit records
remain unscored. Review-findings and branch-findings share the chain engine over
disjoint chains: review-findings reads the commit ledger's chains alone, and
branch-findings the [branch reviews](#branch-review), one chain each. Every reader
that scores a record or freezes its baseline picks them by the record's corpus, through
`mine.corpusChains` or `EvidenceSet.BranchChains`, so no rate mixes the two units.

Before a write, `fix match` and `register` read `mine.Overlap`: of the units the
candidate regex matches, those a recorded class's regex also matches. A commit chain
is shared when each regex matches any of its findings; a branch review only when one
finding matches both, since one review holds a whole branch's findings. `register`
refuses at `mine.OverlapBlock` against a standing rejection of its own corpus. `match`
lists the decisions of every corpus whose classes decide the matched corpus's channel,
so a branch-findings candidate also meets review-findings classes, which `register`
does not refuse it over. Each listed decision names its corpus, and `register`
refuses `--supersedes` with a record of another corpus, which would reopen that
decision on its own corpus's units.
`cmd/intervention.go` constructs the command tree exposed by `steer fix` and its
`intervention` alias; `fix findings` dumps the review corpus and `fix search` ranks its
past findings by shared words.

Inventory mutations serialize across processes with a persistent lock file beside
`interventions.jsonl`. Registration, rejection, scope migration, retirement and
description changes hold `mine.lockInventory` across loading, validation against
the current records and atomic `save`. The operating system releases the lock on
process exit; the lock file stays in place so every writer locks the same inode.
`Save` replaces a complete inventory and takes the same lock, while readers use
the atomically replaced file without locking.

Records bind a class regex, corpus, unit, tier, artifact and explanatory prose.
Eligibility is frozen at registration from harness, repository and changed-path
metadata, independently of matched findings. Scope predicates combine with AND;
scope-all is exclusive. Session records cannot use changed-path scope.
A legacy scope migration recomputes the baseline and starts a new after-window;
changing a frozen scope requires a new record. Baseline writers and scorers use
the same eligibility pass.

Each baseline writer also freezes `evidence[]` (`unitevidence.go`): one entry per
baseline unit the regex matched, tagged with its corpus's `unit` (`chain`, `branch` or
`session`), named by host, start, chain ID or session ID, and
a locator for each matching finding or signal. An entry quotes no text, so the
record keeps naming its units after the transcripts and ledger rows are gone.
`fix backfill-evidence` recomputes the list for a record older than the field from
what this machine still holds and marks each such entry `recomputed`.

Repository scope has two predicates. The basename regex keeps its original
semantics for existing records; the exact repository root introduced with scope
version 3 separates checkouts that share a basename. Chains preserve the whole
root their rows recorded beside the basename; sessions carry the resolved git
root captured at ingestion. Both compare stored roots exactly after separator
and trailing-separator normalization, without resolving historical paths again.
The session's project discovery key is separate metadata. A unit whose evidence
names no repository stays unknown coverage.

A check-tier record binds one check: check id, binding kind and target, resolved
repository, detector digest, current validation receipt, adoption and registered
harnesses. `internal/checkscope/` freezes those facts, because
`internal/gate/mine` may import no adapter; `mine` owns the contract they must
satisfy and the repository-root scope rule. A record written before the binding
existed stays readable as unbound with unavailable execution attribution: its
target names a script, and identity is never inferred from it.

Both engines emit an observation: counts and window bounds, recurrence, guard
firing activity, coverage and identity provenance. Before/after counts are
uncontrolled observations. Standing instructions and other behavior-changing
inputs are not fully recorded, so these counts cannot isolate an intervention's
contribution. Guard fixture results establish behavior within their tested cases.

Guard firing joins differ by corpus. Session scoring joins hook id, harness and
eligible root session. Chain scoring reports firings over the window period,
without claiming they belong to the class's eligible commits. A missing audit log
is unknown activity; it is distinct from a known zero.

A reviewed-tier record's observation carries a `review` reading in place of
firings: over the after-window's eligible review chains, the ledger rows whose
`reviewed_rules_applied` names the rule and the findings `rule_findings` counts for
it. Both engines read it; the session engine selects the chains with the record's
own scope; a project rule counts only the chains of its frozen `rule_repo`, and a
round in `gate.NonReviewPhases`, or one no reviewer answered, never counts; a
project record with no `rule_repo` counts nothing. A finding naming the rule is a
catch. A branch-findings record reads the rows of its branch reviews, which record
the applied rules and their findings as a commit round does. On either chain corpus a
catch the record's regex admits also counts as recurrence, so a reviewed record mined from sessions is registered on the
transcript-friction corpus.

A check-tier record's observation carries its check's executions the same two
ways: `evidence.Gather` reads every repository's live check streams through
`checks.ReadLiveEvidence`, and `mine` joins them on check id and exact root.
Session scoring joins a Stop run's session and harness; chain scoring counts the
window period. Each count is by outcome, with the failures whose run blocked a
turn and the runs of a detector digest other than the registered one. The record
follows its check by id across detector edits and digest format changes: the frozen
digest marks where the lineage began and excludes no run, and only a declaration
under the same id with another binding kind or target (the script, or the test and
its package, frozen as `check_target`) reads as a different check; a binding written
before `check_target` compares the kind alone. The streams are
this machine's only, while review history can hold other machines' commits. A
bound record whose repository has no check evidence here is unknown activity and
missing coverage; an unbound record's attribution is unavailable. The binding's
`check_host` is the `gate.HostID` that registered the fix: when it names another
host and this machine has no evidence, the activity is unknown but no coverage is
missing here. A binding without it keeps the missing-coverage reading.

`gate.HostID` is the name in `~/.steer/host`, pinned from the hostname on first use,
so a hostname change opens no new ledger or session shard. Later lines of that file
are this machine's former names, which `steer host --former` adds: a record frozen
under one reads as this machine's, while a shard under another name stays another
machine's stream. `COMMIT_REVIEW_HOST` overrides the pinned name and turns the
former names off.

`mine.MissingCoverage` and `UnitsExcluded` share coverage interpretation among
scorers and readers. `status.ActionFor` orders actions as inspect, repair, observe:
recurrence outranks missing scope and coverage, while zero eligible after-units or a
unit the window could not count does not itself prescribe repair. An unknown scope,
a session with no project, and a ledger cause (`pending`, `ledger_missed`,
`ledger_overdue`) leave the unit out of the counts and are disclosed; the repair for
overdue local rows is the status entry for `Posture.Unresolved`, not the record. Retirement ends tracking;
`mine.Retire` removes no guard, instruction or repository check.

`cadence.ArtifactOf` reads where the fix a record binds stands now, against the
facts registration froze: a guard's or rule's text digest in its store, a review
entry where the commit gate reads it (the global store, the project store at
HEAD), and a check's declaration, kind and target in its bound repository, with a
moved detector digest noted on a check that is still present. It
sits beside the observation and never enters it. The rules presence reading
compares a document with the current manifest, so a removed rule synced out of
every document leaves no drift; only this reading reports it absent. A project
store resolves from the working directory, so registration stamps the entry's
repository (`<prefix>_repo`) and the reader never matches a project entry against
another checkout. `status` and `cadence` run no git command: the caller loads the
gate's addendum and passes it in.

A fix that reads `present` or `changed` also carries `removed` when its owning
store's archive holds an entry of the same tier and id with a removal after the
record's split, compared in whole seconds. The state keeps its own meaning, so a
removal and a text change can both show. A restore turns an `absent` reading back
into `present`; `removed` keeps the gap visible, and the queue carries the record
as it carries an absent fix. A project review entry's archive is read on disk, not
at HEAD, so a removal that never reached HEAD can still show.

## Firing audits

`internal/firingaudit/` reads the guard audit stream for judging, where
`mine.LoadFirings` reads it for counting: every field the master wrote, the
locators by key presence, and the bundle held inline or in a sidecar. Both
deduplicate on the same key. `Load` stamps each row with the store it came from,
which resolves the row's sidecar and names the master that recorded it. The queue
reads `Audited`, which leaves out the blocks of a guard Steer ships whose policy
keeps it out of the audit; a contest still finds them through `Load`.

`Reach` decides what join a row's own locators allow before a transcript is
opened. Claude Code reaches the blocked call: `cc.Continuation` finds the
`tool_result` carrying `tool_use_id` and walks `parentUuid` forward over every
descendant in file order, so parallel tool results and attachments stay on it. A
second assistant or human child of one entry is a rewind branch, which it counts
and does not follow. A row carrying `agent_id` was recorded inside a subagent,
whose entries live in the agent's own file (`cc.SubagentTranscript`) rather than
the session transcript the row names; `Reach` selects that file and the walk reads
only that agent's sidechain entries. When the agent file is absent it reads the
session file, and a reading that reaches nothing there names the absent file. A
blocked Codex call writes no rollout item, so `codex.Continuation` reads the turn
`turn_id` names, whole. Pi records a block as the `toolResult` carrying the call's
id, which its guard bridge sends as `tool_call_id`; `pi.Continuation` walks the
descendants of that entry along the branch `pi.StopBlock` would follow and counts
the others. A call nested inside another tool's call has no entry, and the reading
says so. Copilot CLI records a denied call's `tool.execution_complete` under the call's
id, which its PreToolUse payload sends as `tool_use_id`. That payload names no
transcript, so `Reach` finds `session-state/<session_id>/events.jsonl` under
Copilot's home on the reading machine (`copilot.SessionTranscript`).
`copilot.Continuation` reads the same agent's events after that completion in
file order, until a person speaks to the main agent, and counts no branch points:
`parentId` names a preceding event, and two events can share one, as a usage
record and the assistant message after it do.

`internal/adjudication/` holds one append-only receipt per judged block. A
receipt records the join granularity, its transcript anchors and its extent
apart from whether the continuation was read, because block correctness and
continuation are separate axes and a missing continuation settles neither.
`Append` refuses a receipt reporting an inspected continuation at a join that
reached none. A receipt states its subject: a guard firing, named by `firing_id`
with one judgment, or a blocked check run, named by `run_id` with one reading per
failure the run reported (a failing check, `check.sh` itself, or an integration
failure), each with its own validity, attribution and continuation outcome. A line
without a subject predates check receipts and reads as a guard. `Latest` takes the
subject, because a run identifier can fall back to decimal and no reader can tell
the two apart by form. `firingaudit.Record` resolves the row and the continuation itself
and copies the implementation stamps, so a caller authors no identity.

A check case is one Stop block: `firingaudit.CheckCases` assembles it from every
repository's live runs and executions and `checks.LiveBlockFollowups`, which
follows each repository apart. Its failures are each check whose execution
failed, errored, timed out or produced no result, `check.sh` itself, and an
integration failure; a check the run never reached asserted nothing and is not
one. `check.sh`'s own failure is required reading only when no declared check
accounts for it. `steer check blocks` stays the facts view of one repository.

A check case is read at `JoinEntry`: no Stop payload names the entry its block
creates, so `cc.StopBlock`, `codex.StopBlock`, `pi.StopBlock` and
`copilot.StopBlock` find it by
`checks.RunIDLine`, the reason's last line, matched as a whole line and narrowed
by the payload's turn key where the harness has one. Pi's block is its own
`steer-check` entry, and its reader follows the session tree's active branch.
Copilot's block is the `agentStop` `hook.end` whose output decided `block`; Copilot
then hands the reason to the model as a user message, which its reader drops
rather than read as a person's turn. Each returns the turn before the block, back to its
prompt and bounded by `ContextSteps`, and the continuation after it; a later
block in the same turn is a `hook_feedback` step, and `Matches` counts repeated
entries. Both harnesses' readers, guard and Stop alike, end a reading
`interrupted` where the harness recorded that the person stopped the turn (Codex
`turn_aborted`, Claude Code's `[Request interrupted by user` text).
`CheckCase.Reach` reports why a case reaches nothing (a run without the
line, no transcript path, a transcript gone, a harness with no Stop runner).

A check failure's reading applies per detector: `adjudication.DetectorApplies`
compares the execution's `detector_digest` with `checks.InstalledDetectors`, read
once per repository. Beside current, historic and unknown, a failure with no
detector of its own (`check.sh`, wiring) is `unmanaged`, and one whose repository
or detector does not read now is `unavailable`; a check no longer declared is
historic.

`Queue` offers unread rows of the installed guard, plus a judged row whose
continuation nobody read while that transcript is still on this machine. The
judgment's value queues nothing. Check blocks share the queue under the same
revisit rule. A block is owed while one of its declared-check failures is current
or moved (`CheckFollowup.Detector` changed, or `Undeclared` at the session's next
Stop); a block with no declared-check failure is always owed, and the rest go to
`--other` beside historic guard rows. Each case belongs to a unit (a guard in its
store, or one failure kind of one repository's check.sh). `Queue` takes the units
in turn, the fewest clean readings under their current identity first, and a
unit with `SaturationReadings` clean readings and no wrong block becomes the
reserve, listed after every owed case. An owed or reserve case with a flag (a
contest names it, the session's next Stop saw the same tree with no contest, it is
a unit's first block of several in one session, or a failure moved) goes ahead of
both in its own round-robin, whose turns count in the owed one; a flag never
lifts a case out of `--other`. `--subject` narrows the queue and
`--hook` lists guards only. `show` and `record` take a firing or a run
identifier (`--subject` settles one both carry); `ShowCheck` adds the records'
follow-up and `FitCheck` withholds prior readings, then continuation from the
tail, then context from the oldest end, never the run or its failures.
`RecordCheck` refuses a failure the run did not report and an unread required
one, and copies each failure's outcome and detector digest from its execution. `cmd/audit.go` groups rows per store and hook
name, because two stores can hold a guard of the same name and their rows are
not interchangeable; `claude.ReadMasterIdentity` reads each store's registered
master for the installed stamps.

A row that records no real work, such as a block a test run caused under the
operator's guard store, is retired by an exclusion rather than removed: the audit
stream stays append-only. `adjudication/exclusion.go` holds the stream beside the
receipts, keyed by `mine.RowDigest`, the digest of the row's own line, because a
legacy row carries no other identity. Both loaders stamp that digest. The queue,
`Cover` and `evidence.Gather` read the same `Excluded` set; `gate/mine` reads
none. An exclusion states its subject: a check.sh Stop block is retired by run
(`adjudication.ExcludedRuns`, `firingaudit.CorrectCheck`), and the queue, check
coverage, contest counts and `evidence.CheckRuns` leave it out while
`runs.jsonl`, `executions.jsonl` and `steer check blocks` keep it. `status.newestFiring` keeps excluded rows, because a test block still shows
that the master executed.

A blocked agent contests a block it holds wrong for its task with `steer contest`.
The runtime allocates one firing identifier per block and puts it in both the row
and the footer, so the contest names a row the agent cannot otherwise see. The
footer offers the contest first and names removal as the user's decision, with
the scope that holds the guard; its `steer hook: NAME · ` prefix is the key
`report.hookBlockSnippet` cuts at. `adjudication/contest.go` holds the stream beside
the receipts. A contest is a complaint, never a receipt: no coverage or queue
reader counts it, it changes no enforcement, and `firingaudit.Contest` copies the
row's identity, or records the contest unmatched when no store read holds the row.
A row's `contest_protocol` says which footer the agent saw; a row without it
predates the contest.
`firingaudit.Contests` is the one reader, behind `steer audit contests`. It joins
the stream to the rows on disk now, per guard and store, and counts distinct
firing identifiers: contested, unread and not offered are separate counts, and a
contest of an excluded row or of no row read here is listed apart from them.

A check.sh Stop block offers the same contest by run: the reason's line above
`checks.RunIDLine` names `steer contest --run RUN_ID`, and the run records
`contest_protocol` as a row does. A contest states its subject as a receipt does
(a legacy line is a guard contest), `adjudication.Contested` takes the subject,
and `firingaudit.Contests` reports check blocks per repository with the same
distinct counts.

## Cadence, status and controls

`internal/cadence/` coordinates evidence scoring and transcript mining into a
versioned queue. `Refresh` is the pure computation; the refresh command writes
queue, session snapshots and freshness state under the neutral evidence root.
`steer report cadence` is the fail-open SessionStart entry point: it launches a
stale refresh in the background and emits deduplicated operator nudges, including
stale-master and drifted-rules notices, each once per distinct condition. The queue carries attention records, candidate pointers,
unscored record ids and corpus sweep summaries. The tier does no semantic
grouping: a transcript cluster key is the user's own wording, so it merges
verbatim repeats only, and a count over such a key measures phrasings rather than
recurrences of one problem. A corpus therefore contributes one candidate pointer
sizing its ungrouped pile, never one row per item, and carries a few
strength-ranked examples for a reader. Naming classes is the skill's work on both
corpora, over the full dumps.

The transcript pointer is counted from this host's snapshot shard, never from a
transcript scan, so a status read costs no transcript decode. `report.CorrectionClusters`
groups stored correction signals through the scanner's own accumulator and ranking;
the stored form keeps whole-second times and no surrounding turns, and a shard keeps
rotated-away transcripts, so the pointer can differ from a live report at those
edges. Another host's shard stays out: a live report reads only this machine's
transcripts. A snapshot build writes `coverage.<host>.json` (`sessions.Coverage`:
time, window, harness and scope target) only when discovery under every existing
harness root reported no error, every file it selected was read and the shard was
saved; a build that missed a file keeps the previous record. An adapter skips an
unreadable subdirectory without an error, as a live scan does, so the record does not
cover that. When no record covers the queried window and scope, or the shard does not
read whole, the queue carries no transcript pointer and the corpus row names the
refresh that builds one, because absent evidence is no reading of zero corrections.
The build time (`refreshed_at`) reaches the status row only: the queue's bytes are the
nudge's change key, and a time that moves on every build would re-nudge.

A pile can stay undecided after a pass reads it: a one-off finding gets no
class. `steer report mark-read` stores, per corpus, the size of the pile the pass
left in the queue (`cadence.ReadMarks`), and a refresh drops the mark of a pile
that emptied. The status line and the nudge count a pointer only when its size
differs, and `steer status` reads it as `unread`. A new item, or a chain a retired
class returns, changes the size; a pile where one item was decided as another
arrived keeps its size and reads unchanged. The dumps and `steer status --json` still list the whole pile,
so a later repeat of a one-off can still join it into a class.

The review dump also orders that pile by what a pass read. A whole-pile
`mine findings --undecided` (no `--since`, `--strict-joins` or `--ledger`) whose
output was written in full narrows `findings_shown.json` to the residual findings
it printed (`mine.FindingKey`: host, chain start, verdict, text), so the pending set
holds only what every dump since the last mark showed. `mark-read` makes it the
kind's read set (`findings_read.json`). The next dump
prints the chains with an unread finding first, then the rest under `=== read
before`. A covered finding is not recorded as shown, so it leaves the read set, and
retiring or superseding a class drops the findings its regex matches from the read
and pending sets (`forgetRead`); a finding a class stops covering reads as new. The key files
change under the inventory lock. A chain reviewed after the dump is in no shown
set, so a mark at the end of a pass does not hide it.

Under each unread finding the dump lists the read findings that share the most words
with it, and `steer fix search` lists them for a description the reader writes
(`internal/gate/mine/similar.go`). Both rank by the cosine of `mine.Terms` weighted by
rarity, and both list a fixed number, so what a pass reads for one new finding does not
grow with the history. A search covers the read set of its kind, leaves out findings a
live class covers or caught after its install, records nothing as read, and fails when
the read set does not parse.

The queue also carries the open steps in the repository the refresh ran in. The
deterministic tier reads the check stores only, so no harness adapter enters it;
the runner's registration reaches a reader through the status snapshot. A stale
receipt is not an open step: a stale check keeps running.

`internal/status/` composes the read-only `SystemStatus` for the TUI. The terminal
renders only the verdict and its issues (`status.HealthOf`), which also read
`status.ReadinessOf`. Healthy covers installation and configuration: an issue is
attention, could-not-check, or information that leaves the verdict alone, and a
required reading Steer cannot make blocks healthy. `status.BuildIssues` orders releases
by version from stamps read with `debug/buildinfo`, without running a binary; a
difference involving a development build has no order and no repair. The startup
notice reads the same comparison. A stale guard runner and outdated self-protection
are readings against the running CLI's own runtime and guard, so their repair in
`HealthOf` follows `Builds.CLIToHooks`: one `steer bin install` covers the global
runners and the guard from a CLI ahead of the hooks, and is named with its condition
across a development difference; while a plugin copy is ahead, its install covers them
instead, so no two installs are offered; a CLI behind the hooks names the stable
executable's own `status`, because its install or rebuild would move them backward.
Uninstall leaves no record of a removed harness, so a global-scope harness with no
Steer registration of any kind reads not registered rather than detached, whether it
was never set up or removed: `status.globallyRegistered` decides it, and a harness
with any other Steer registration still reads detached, and an empty global rules
section in such a harness is not read as drift. A rules document that such a
harness shares with a registered one is read on the registered harness's row.
`status.GuardTargets` is the one rule for which harnesses a command naming no
harness writes to: in the global scope the installed harnesses holding a Steer
registration or a rules section of their own, or every installed one while none
does; in the project scope every installed one. The CLI's guard, rule and hooks
commands take it through `currentRegistrars`, and the dashboard's guard actions (a
archive, restore) take it when the action runs, not from
its snapshot, so an uninstall run elsewhere while it is open is seen.
`status.RebuildRepair`, `DetachedRepair` and `RulesRepair` name `--harness` per
registered or detached harness while an installed one holds no part of the scope;
the verdict, the startup notices, `bin install` and the dashboard all take that
repair, and the dashboard's rebuild and sync actions register only in the
harnesses `status.RepairTargets` names, read when they run. A harness named with
`--harness` or `--all-harnesses` is written to as named.
`--json` is a projection of it (`status/json.go`): one summary row per record, whose
observation `steer fix score --json` carries under the same id, guards and
the self-protection reading as `posture.protection`, guards from both scopes, the readiness answer as `posture.readiness`, and the verdict
as `posture.health`. The TUI lists one scope because it mutates that scope.
Shared problem, evidence and formatting helpers keep human summaries aligned;
wire version constants and schema tests own machine compatibility.
`vocabulary_test.go` checks display literals; dynamic stored values also need
translation at rendering boundaries.

A Claude Code mod's `tool.call` handler runs before every settings-file PreToolUse
hook, so it can keep a guard master or the commit gate from running, and its
`tool.check` handler can approve a call they blocked. Only managed-settings hooks
run ahead of mods. `internal/mods/` lists the enabled plugins that declare a hooks
module and joins them to the inspection cache (statestore component `mods`) that
`steer mods inspect` writes from `claude plugin validate --json`. `posture.mods`
reads that cache by a file fingerprint and starts no process, so a mod without a
current inspection reads as uninspected, never as safe. Readiness lists bypass-capable
and uninspected mods as unverified beside a Claude Code registration.

Every guard runner starts under `python3`, and a runner that cannot start allows
every call. `posture.guard_interpreter` is a PATH lookup in the status process, a
proxy like a registration's `resolvable`: it can prove the interpreter absent and
never prove a hook runs. The JSON always carries it; the text `steer status` prints a
section for it only when it is missing and a runner is registered.

The check tier is one section of that snapshot, read through
`checks.StateOf`, the single reader of a repository's check state that `steer
check list` and the queue share. A repository's declaration, this machine's
adoption, the runner's registration and an observed execution are four separate
readings, and none of them substitutes for another: an aggregate `check.sh`
outcome attributes no result to a particular assertion, and a run the repository
lock turned away never stands in for the result of the run that held it.

Arming distinguishes registered configuration, command resolution from this
process, and observed corpus activity. Resolution is a proxy for the harness's
environment; activity does not identify scope or prove current trust. Readiness
reports detectable setup problems with repairs and keeps trust uncertainty
separate. Pi keeps no hook approval record, so each Pi bridge carries the load
recorder (`internal/pi/bridge_load.ts`): it reads its own bytes when Pi imports the
module, and at each `session_start` writes their resolved path and digest to
`~/.steer/state/pi-loads/`, since Pi reuses an imported module across `/new`,
`/resume` and `/fork`. `status.PiTrust` reads that record (`pi.LoadOf`) as the
row's trust: approved when Pi loaded the file's current bytes, modified when it
loaded earlier bytes, missing when no session loaded it, unknown when a record
cannot be read. One record per file names the bytes the newest session start ran, so approved covers the
Pi processes started, or sessions reloaded with `/reload`, since the file last
changed (`/new` and `/resume` keep the imported module); in project scope, only
those that trust the project, since an untrusted process loads no project extension.
The readiness headline and the `commit-gate install` and `check install` summaries
say so for a Pi channel (`status.PiLoadedSessions`). In project scope the nearest saved decision in Pi's
`trust.json` (`pi.ProjectTrust`) comes first, and a declined project is disabled. A
bridge an older Steer wrote has no recorder and reads unknown; `bin install`
rewrites a global one (`pi.RefreshBridges`) and leaves a project one, which the
repository may commit, to the install that wrote it. A resolver problem is a step beside the reviewing answer, never a reason
to withhold it; one working resolver reads every harness's ledger. Machine-local absence describes only the evidence available here.

`internal/tui/` provides Arming, Problems, Fixes, Reviewer and Diagnostics panels.
Mutations call shared lifecycle/settings functions and recompose status afterwards.
A fact appears on the panel that acts on it: waiting review outcomes on Arming,
the repository's checks and their last run on Fixes. Diagnostics holds the
issues that ask for a step, the history counts and the technical block.
Problems lists tracked records first, then the candidate pointers: a tracked row
offers a key that acts on it and a pointer row offers only the handoff. Authoring
goes through the skills. Fixes lists guards, rules, review prompt entries and the repository's
checks, each with its own state, after any maintenance a detected issue asks for;
the Archived section opens from a row that counts it. `fixRows` returns rows in render order, because the cursor walks that list. A project addendum entry is read on disk and at
HEAD through `status.AddendumInventory`, which `steer commit-gate addendum list`
shares, so an entry removed on disk but still committed stays listed. Every fix
archives through its tier's remove function except a guard Steer installed: enter
and x on a factory orphan name `steer remove <name>` for its scope, and on a
guard Steer ships the setting its policy names. The Reviewer panel edits the
before-PR review gate's two keys beside the branch reviewer's, and a write of
`branch_reviewer.before_pr` installs or removes the gate as `steer config set`
does; its row reads `status.GuardLine` over `Posture.BeforePR`. Self-protection is
edited by command alone. The Archived section shows the newest
entry of each tier and id per store and restores it through the same code as
`steer archive restore`. Check adoption, replay and restore run as background
commands; the check runner's registration belongs to Arming. Shared styles and geometry
tests own wrapping and terminal layout details.

`internal/statusline/` renders the Claude Code status-line row;
`internal/claude/statusline.go` owns registration. An occupied slot requires an
explicit wrap or replace choice. Wrapping preserves the child's command for
removal/restoration and isolates child failures from Steer's own row.
