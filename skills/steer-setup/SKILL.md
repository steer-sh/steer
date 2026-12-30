---
name: steer-setup
description: Set up steer after installing the plugin — pick a reviewer (a CLI or an OpenAI-compatible API) and model, arm the commit gate for this agent, and place the stable executable. Use for first-time steer setup, when adding a second harness (Claude Code, Codex, Pi or Copilot CLI) to an existing steer install, or when the user asks to configure, arm or repair the commit gate. Also arms repository checks at turn end and moves a personal check gate into Steer.
user-invocable: true
compatibility: Runs the bundled launcher at the plugin root (CLAUDE_PLUGIN_ROOT on Claude Code, two directories above this skill on Codex, Pi and Copilot CLI), or the steer CLI from PATH. Writes ~/.steer/config.json and the invoking harness's hook registration. Needs an installed, authenticated reviewer CLI — claude, codex, agy, pi or copilot — or an OpenAI-compatible endpoint and an API key the user stores in their own terminal.
allowed-tools: Bash(steer *), Read
---

# Steer Setup — configure the reviewer, arm the gate

This skill takes a machine from "the plugin is installed" to "a commit here gets
reviewed". It writes only what is missing.

**Never overwrite a reviewer that is already configured.** The reviewer's provider,
model, effort and run count are the user's choice, and the ledger stamps them on every
review. A user who set steer up in Claude Code and is now adding Codex needs the new
harness registered and the reviewer left exactly as it is.

## Step 0: Resolve the CLI

`<STEER_BIN>` in a command stands for the launcher's absolute path. Write that
path in its place, quoted for the shell when it holds a space, a quote or another
metacharacter, and run the command as it stands, never through a shell
variable or a `${…}` expansion: the harness cannot check those before they run,
so a user's "don't ask again" would never match. The launcher is
`${CLAUDE_PLUGIN_ROOT}/scripts/steer`. If that path begins with `$`, the harness
filled in no plugin root: the launcher is `scripts/steer` two directories above
`<SKILL_DIR>`, the absolute directory that holds this SKILL.md, which the harness
names when it loads the skill; write it without `..`. A `steer …` command named in
prose runs the same way.

```bash
<STEER_BIN> --version
```

If that command fails, run `steer --version` once, and when it succeeds use
`steer` as `<STEER_BIN>` from then on — a machine may carry an
installed CLI beside a plugin root this session cannot read. If neither runs, stop
and say steer could not be resolved. Do not try to install it by another route.

## Step 1: Read what is already there

```bash
<STEER_BIN> config show
<STEER_BIN> status --json --to-file
```

`--to-file` writes the output to a new file and prints only that file's path;
never redirect it to a path of your own. Read that status file with the Read
tool, to its end. Its `posture.commit_gate[]` has
one row per harness per scope, with `harness`, `scope` and `registered`.

When `posture.guard_interpreter.found` is false, tell the user once: guards run
under `python3`, which this shell cannot find, and a guard that cannot start allows
every call. If the harness cannot find it either, any guard already installed, or
added later, enforces nothing until they install Python 3. Setup continues, because
the commit gate and repository checks do not need it.

Read both before you write anything. They tell you which of two paths you are on:

- **First-time setup** — `config show` reports every value as the shipped default and
  the settings file is not written yet. Do Steps 2 through 5.
- **Adding a harness** — the settings file exists and names a reviewer, or a
  `posture.commit_gate[]` row is `registered`. **Skip Step 2 entirely.** Do Steps 3 through 5 for the new
  harness only, and tell the user which reviewer the existing configuration uses so
  they can see that it did not change.

Fail soft on either command: report the error in one line and ask the user how to
proceed rather than guessing at the machine's state.

## Step 2: Choose the reviewer (first-time setup only)

Steer ships no reviewer default beyond a fallback. Ask the user, and suggest from
what they actually have installed.

```bash
<STEER_BIN> config providers
```

Each row is a provider id, its name, the executable it calls and whether that
executable resolves here. Present the `available` ones first. The
`openai-compatible` row calls no executable: it sends each review to an
OpenAI-compatible endpoint, such as OpenRouter, with an API key, and needs no
reviewer CLI. When no reviewer CLI is `available`, offer it first. An executable that
resolves is not proof the reviewer runs — it may be unauthenticated — and a `missing`
one is still a valid choice if the user is about to install it. Say both plainly
rather than filtering the list. Step 5 runs one test review, which is the proof.

The reviewer is independent of the agent writing the code. A user working in Codex
may prefer the Claude Code reviewer. Ask; do not infer from the harness.

When the user chooses `agy`, tell them two things before you write the choice:

- A review runs under Steer's own `agy` settings in a private home, with a copy of
  their `agy` login. Their own permission rules, hooks and plugins do not apply, and
  a review adds nothing to their `agy` history.
- The reviewer can read files and run read-only commands (`grep`, `ls`, `cat`,
  `git log`/`show`/`diff`). `agy` cannot keep those reads inside
  the repository, so a file outside it that a review reads reaches the model provider.

When the user chooses `pi`, tell them three things before you write the choice:

- Pi keeps its own login (`pi auth login <provider>`), and reviews use it. A review
  loads none of their Pi extensions, skills, context files or project `.pi/`
  configuration and saves no session.
- A review can read, search and list files but has no shell or edit tool. Those
  reads are not limited to the repository: a file outside it that a review reads,
  for example because a diff asks it to, goes to their model provider.
- Pi has no reviewer default in Steer. Ask for the model as `provider/id`, as
  `pi --list-models` prints it, and write it in the model step below.

When the user chooses `copilot`, tell them three things before you write the choice:

- A review uses their Copilot login from the system credential store, or a
  `COPILOT_GITHUB_TOKEN`, `GH_TOKEN` or `GITHUB_TOKEN` variable. A login that
  Copilot stored as plain text, which happens on a machine with no credential
  store, does not reach a review; there, export one of those variables for the
  harness.
- A review loads none of their Copilot hooks, plugins, MCP servers or
  instructions, saves no session, and has no shell, edit, memory or web tool.
- Each reviewer run is one Copilot session and counts against their Copilot
  plan; a commit costs as many sessions as the panel has runs. Copilot has no
  reviewer default in Steer: an empty model lets Copilot choose.

When the user chooses `openai-compatible`, follow **The API reviewer** below
instead of the rest of this step.

Then ask for the model. Write the provider first, then read the model Steer would use
for it when none is set:

```bash
<STEER_BIN> config set reviewer.provider <provider>
<STEER_BIN> config show
```

Offer the `reviewer.model` value `config show` prints as the default, and accept any
model name the user types instead: Steer keeps no model list, so a newer model works
the day it ships. A user who accepts the default needs no model written; a value
ending in `-default`, such as `agy-default`, names the CLI's own default and is never
a model to write. Write a model only when the user names a different one:

```bash
<STEER_BIN> config set reviewer.model <model>
```

Show the user any warning `config set` prints.
Leave `reviewer.effort` and `reviewer.runs` alone unless the user asks: three parallel
runs is the shipped design, and each run costs their reviewer account.

### The API reviewer

Tell the user once, before you write anything: every reviewed diff goes to the
endpoint they name. Through a router such as OpenRouter, it can also go to the
model provider the router picks.

1. Ask for the base URL, up to but not including `/chat/completions`, for example
   `https://openrouter.ai/api/v1`. A model server on this machine, the user's
   private network or a tailnet can use plain `http`, for example
   `http://192.168.1.20:11434/v1`; any other host needs `https`. Write the provider
   and the URL:

   ```bash
   <STEER_BIN> config set reviewer.provider openai-compatible
   <STEER_BIN> config set reviewer.api.base_url <url>
   ```

2. Ask for the model, as the endpoint names it, and write it. This provider has no
   default model, so the model is required:

   ```bash
   <STEER_BIN> config set reviewer.model <model>
   ```

3. Ask whether the user keeps the key in an environment variable. If yes, write the
   variable's name, never its value:

   ```bash
   <STEER_BIN> config set reviewer.api.key_env <VARIABLE_NAME>
   ```

4. Otherwise tell the user to run this in a separate terminal of their own, not
   through this agent and not with the `!` prefix. Give it with `<STEER_BIN>`
   written as Step 0 resolved it: their shell may have no `steer` on PATH.

   ```bash
   <STEER_BIN> reviewer key set
   ```

   It reads the key with no echo into a file only they can read, and refuses input
   that is not a terminal. Wait until the user says it is done.
   The reviewer does not run without a key. For a local server that checks none, tell
   the user to enter any placeholder text.

5. Check where the key comes from. The command prints `env <NAME>`, `file` or
   `missing`, and never the key:

   ```bash
   <STEER_BIN> reviewer key status
   ```

Offer file tools, and let the user decide. With `reviewer.api.tools` set to `auto`, the
reviewer can read further files of the commit beyond the diff, so it can find a defect
that the diff alone does not show. Say what that costs before you write the setting:
each file it reads also goes to the endpoint, and each turn sends the conversation again,
so a review can use many times the input tokens of a diff-only review. Leave the setting
unset (off) if the user declines:

```bash
<STEER_BIN> config set reviewer.api.tools auto
```

A model can answer empty after a tool call. An `empty` count in `reviewer_outcomes` on
real commits means that this model does not suit tools: choose another model or turn
tools off.

Step 5 runs `commit-gate test-reviewer` as for every reviewer. A pass there proves
the endpoint, the model and the key from this agent's shell. The gate runs in the
harness's hook process, whose environment can lack a variable this shell has, so an
`env` key is proven only by the first real review. Say so to the user. A `no_key`
outcome in `steer status` is that case; the key file has no such gap.

## Step 3: Arm the gate

Ask which agent will make the commits, and offer the agent running this skill
first. It is Copilot CLI when `<SKILL_DIR>` sits under `~/.copilot/`; Copilot
names no plugin root, so Step 0 found the launcher above `<SKILL_DIR>`. The
`posture.commit_gate[]` rows from Step 1 already show which harnesses are
registered, so name those and do not re-arm them. A `pi` or `copilot` row appears
only where that agent is installed or armed, so offer an unregistered one with the
others.

```bash
# one of:
<STEER_BIN> commit-gate install --harness claude-code --scope global
<STEER_BIN> commit-gate install --harness codex --scope global
<STEER_BIN> commit-gate install --harness pi --scope global
<STEER_BIN> commit-gate install --harness copilot --scope global
```

`--scope global` covers every repository. Use `--scope project` in the current
repository instead when the user asks for one repository only. Copilot CLI runs a
repository's Claude Code hooks, so `--harness copilot --scope project` writes
Claude Code's registration in `.claude/settings.json`, and its global gate stands
aside in a repository that registers that one.

The command prints the conditions that are not yet true and the command that clears
each one. Relay them; do not summarize them away.

**On first-time setup, offer the before-PR review gate** here, before Step 4
installs self-protection, which blocks an agent from changing this setting. Skip it
when Step 1's `config show` already reads `branch_reviewer.before_pr` as `on`, on
the adding-a-harness path, when Step 3 armed one project only (the gate is a
global guard and would hold pull requests in every repository), and when the
reviewer is `copilot` with no `branch_reviewer.provider` set, since
branch review refuses it. Ask in one
question: with it on, an agent's `gh pr create` on a branch of two or more commits
(`branch_reviewer.before_pr_min_commits`) is denied until `/steer-review` has
reviewed HEAD and recorded its rulings on any findings. It is off by default;
"Sleep 5 min" on the block pauses it, and `steer config set
branch_reviewer.before_pr off` turns it off. On yes, when Step 1's
`posture.protection.store` is not `absent`, self-protection is already installed
and blocks an agent from this command: give it to the user to run in their own
terminal, with `<STEER_BIN>` written as Step 0 resolved it. Otherwise run it and
relay the line it prints about installing the gate:

```bash
<STEER_BIN> config set branch_reviewer.before_pr on
```

## Step 4: Place the stable executable

```bash
<STEER_BIN> bin install
```

This copies the binary to `~/.steer/bin/steer` and repoints every registration at
that absolute path. It installs Steer's self-protection, a global guard that blocks
an agent from changing Steer's own files and settings, and from removing Steer's
entries from an agent's configuration or turning its hooks off, in each agent
holding a global Steer registration. Other edits to those configuration files
pass when made with the Edit or Write tool; a shell write to one is blocked. When its output says it installed
self-protection, tell the user so, and that `steer config set protection.self off`,
run in their own terminal, turns it off; relay a Codex approval line it prints. A
project-only setup gets none. It
also rebuilds a global guard runner built by an older Steer, and prints the rebuild
command for a stale project runner; relay that line. A registration naming the bare word `steer` is resolved on PATH
at hook time, and neither harness reports a command it cannot resolve: the tool call
runs, the hook is skipped, and nothing says so. After a plugin update, the next
session start runs this install from the updated plugin itself.

Then tell the user how to get `steer` in their own shell, because the plugin's PATH
entry belongs to this agent's tool calls and not to their terminal:

```bash
export PATH="$HOME/.steer/bin:$PATH"    # add to ~/.zshrc or ~/.bashrc
```

**Carry existing guards and rules into this harness, on every setup.** Guards and
instruction rules are registered only in the harnesses installed, and in the global
scope set up for Steer, when they were written. So a harness installed later has no guard runner and no `## Steer Rules`
section. A clone of a repository whose `.steer/hooks` store a teammate committed
is in the same state when the teammate used a different harness or did not commit
their harness configuration. Read the two readings that name this:

```bash
<STEER_BIN> status --json --to-file
```

Read the file whose path it prints with the Read tool, to its end; a harness can show only the start
of a long command output.

In `posture.masters`, a row whose `state` is `detached` is an installed harness
that runs none of that scope's guards. In `posture.rules`, a row whose `state` is
`drifted` is a harness whose rules section differs from Steer's manifest. For
each scope with either row, name the harnesses to the user and ask before you run:

```bash
<STEER_BIN> hooks sync --scope <global|project> --harness <claude-code|codex|pi|copilot>
```

Run it once per harness you named. When Step 3 did not arm the global gate in the
harness you are setting up (the gate went to another harness or to one project),
also name it to the user, ask as above, and run
`hooks sync --scope global --harness <id>` for it:
a harness with no global Steer registration of its own reads neither detached nor
drifted, and a sync that names no harness leaves it out.

When the harness you are setting up is Pi or Copilot CLI, `posture.rules` holds no
row for it until its document carries a Steer rule in that scope, so Steer's rules
never read drifted there, and a project on a machine without Claude Code may hold no
`rules[]` row at all. For each scope where `<STEER_BIN> guard list --scope <scope>`
lists a guard or `<STEER_BIN> rules list --scope <scope>` lists a rule, name that
harness to the user, ask as above, and run
`hooks sync --scope <scope> --harness <pi|copilot>`. In a repository Copilot reads
Claude Code's files, so its project sync writes `CLAUDE.md` and
`.claude/settings.json`.

Sync registers the runner the store already holds and rewrites each harness's
rules section. Lines written by hand inside that section are removed; the rest of
the file is left alone. In project scope these files are usually committed, so
the user sees a diff in `.claude/settings.json`, `.codex/hooks.json`,
`.pi/extensions/steer-guards.ts`, `CLAUDE.md` or `AGENTS.md`. Copilot's global
files are `~/.copilot/hooks/steer-guards.json` and `~/.copilot/copilot-instructions.md`. Sync never writes the store. If it refuses because the runner does
not carry the store's guards, relay the refusal. The repair it names, `hooks
rebuild`, rewrites the shared runner for the whole team, so it is the user's call.

## Step 5: Name the trust step, then confirm

Each harness decides whether a registered hook actually runs:

- **Claude Code** — the registration runs unless a mod stops it. A mod is a plugin
  with a JavaScript hooks module: its `tool.call` handler runs before every
  settings-file hook and can answer a call so the gate never runs, and its
  `tool.check` handler can approve a call the gate blocked. Run
  `steer mods inspect`; `steer status` then names each enabled mod that can do this,
  and each one no inspection covers.
- **Codex** — restart Codex, then review and approve the hook definitions in `/hooks`.
  Until then the gate is registered and not enforcing.
- **Pi** — Steer writes each channel as an extension file, which Pi reads only when
  it starts or reloads: tell the user to run `/reload` in this session, or to start
  Pi again. A global extension in `~/.pi/agent/extensions` then runs. A project
  extension in `.pi/extensions` runs only once the user trusts the project: Pi asks
  when it starts in an untrusted project, and `/trust` saves the decision. Until then
  the gate is registered and not enforcing. Pi's `codemode.mode: "only"` setting
  hides the top-level bash tool while codemode is active, and the gate refuses a
  commit made inside a codemode script, so then no commit can pass. When `steer status` names
  this, tell the user before you finish: set `codemode.mode` to `"on"` with `bash`
  among Pi's startup tools, or keep the gate off for Pi; either change needs
  `/reload` in an open Pi session.
- **Copilot CLI** — a global hook file in `~/.copilot/hooks/` runs with no approval;
  tell the user to start a new Copilot session so it is read. A repository's Claude
  Code hooks, the project scope, run only in a folder the user has trusted in
  Copilot. Copilot has no status line, and the gate's resolver reads no Copilot
  transcript, so review outcomes are not read back into the ledger.

Then check that the reviewer answers. This sends one small sample diff to the
configured reviewer and writes no review record:

```bash
<STEER_BIN> commit-gate test-reviewer
```

In Codex, when its output says the shell runs in Codex's sandbox with the network
off, run it again once with escalated permissions: Codex's commit hook runs outside
that sandbox.

If it exits non-zero, relay its output verbatim and stop here: until the reviewer
answers, every commit goes through unreviewed. The usual causes are a reviewer CLI
that is not signed in and a model name the CLI does not know. Run it again after the
user fixes the cause. Do not report setup as complete while it fails.

**When Claude Code is armed, offer the status line**, in any harness. Steer's row
shows, at every Claude Code prompt,
whether a commit here is reviewed, by which reviewer, and the one command that
changes the answer. Nothing else installs it. Ask the user; on yes:

```bash
<STEER_BIN> statusline install --scope global
```

When the user already has a status line, it writes nothing, exits 1 and names two
choices: `--wrap` keeps their row above Steer's, and `--replace` discards it. That
exit is the question, not a failed setup: do not retry it. Relay both choices and
run the one the user picks; never choose `--replace` for them. Codex, Pi and Copilot CLI have no status line; skip this step
only when Claude Code is not armed.

Finish by reading the answer back:

```bash
<STEER_BIN> status
```

Report its first line and each issue under it verbatim. Do not claim the gate is armed on the strength
of the write alone: registration is the weakest of four states, and only an observed
review proves the whole path. A passing test review proves the reviewer, not that the
harness delivers the hook. Tell the user to make a code change and commit normally.
A small or prose-only change skips review, and the gate prints a line that says so
and why; a skipped review is not a clean review.

End with the report: tell the user to run `/steer-report` as the first message of a
new session, not in this one. The report reads their past sessions, and this setup
conversation takes context and cost that the report needs.

Tell the user that before they open a pull request they can run `/steer-review`,
which reviews the whole branch with the same reviewer unless they set a branch
reviewer, by asking the agent or in the dashboard's Reviewer panel.

## Step 6: Repository checks (only when the user asks)

A repository check blocks the end of an agent's turn while the repository's
`check.sh` fails. The `steer` and `steer-report` skills arm a repository through
this step too, and pass the scope they chose; setup itself uses `global`.

**First, look for a personal Stop hook that already runs `check.sh`.** Steer
recognizes a personal gate by its `check-gate.py` hook script and the approval
list at `~/.claude/check-gate-approved.txt`. When one exists, do not register the
runner beside it: both would run `check.sh` at every Stop. Move it as the end of
this step describes, instead of steps 1 and 2.

Three separate facts arm a repository, and none implies another:

1. **The Stop runner is registered** in the harness:
   `<STEER_BIN> check install --harness <claude-code|codex|pi|copilot> --scope <project|global>`.
   In Codex, the user must approve the new Stop hook in
   `/hooks`; Steer cannot read that trust record, so `check install` reports the
   step as unknown. In Pi, the runner starts after `/reload`, and in project scope
   after the user trusts the project, as Step 5 says. In Copilot CLI, `--scope
   global` writes `~/.copilot/hooks/steer-checks.json`, and `--scope project` is
   Claude Code's runner, which Copilot runs in a trusted folder.
2. **The repository is adopted** on this machine: `<STEER_BIN> check adopt`
   inside it. Adoption replays each declared check and runs `check.sh` in
   isolation first, and it refuses on any failure. A registration alone runs
   nothing, and a clone at another path is not adopted. Tell the user that
   adoption trusts the repository, not this version of `check.sh`: a later pull
   that changes `check.sh` or a detector runs at the next Stop with no new
   approval.
3. **A run is observed**: `<STEER_BIN> check list` shows the latest `check.sh`
   run and each check's latest execution.

Relay what `check install` and `check adopt` print, as in Step 3.

**Moving a personal gate.** Preview the move first:

```bash
<STEER_BIN> check migrate
```

The preview writes nothing. Show it to the user: it classifies each approval as
already adopted, importable, without a `check.sh`, or without a repository. Run
`<STEER_BIN> check migrate --apply` only after the user says yes. Apply adopts
each importable repository the way `check adopt` does. It replaces the personal
hook with the runner only when no approved repository with a `check.sh` stays
unadopted, so a refused import keeps the personal hook in place. It never deletes
the approval list or the hook script.

## What this skill does not do

- It never authors guards or installs presets. `/steer` writes the fix for a rule.
  Setup only registers the guards a store already holds.
- It never writes a check. `steer check guide` is the authoring contract, and
  `/steer` or `/steer-report` routes a rule or a recurring problem to a check.
- It never registers an intervention or reads the evidence corpora. `/steer-report`
  does that once there is evidence to read.
- It never changes an existing reviewer. `steer config set` is the user's own command.
- It never asks for, reads, prints or writes an API key. The user stores it with
  `steer reviewer key set` in their own terminal.
