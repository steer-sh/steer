# Steer

![Steer catches a missing auth check before commit, finds it recurring, installs a turn-end check, and monitors it](docs/demo.gif)

Steer is an agentic feedback loop. Independent reviewers check your agent's code before it commits. Over time, Steer finds the problems that reoccur and proposes fixes to prevent them. These fixes are audited for efficacy, and can evolve over time if your needs change.

Steer currently supports Claude Code, Codex, GitHub Copilot and Pi Coding Agent on macOS and Linux. It should work ok in WSL but that isn't a tested platform.

Website: [steer.sh](https://steer.sh)

## Install

For Claude Code:

```bash
claude plugin marketplace add steer-sh/steer
claude plugin install steer@steer-marketplace
```

For Codex:

```bash
codex plugin marketplace add steer-sh/steer
codex plugin add steer@steer-marketplace
```

For Pi:

```bash
pi install git:github.com/steer-sh/steer@release
```

For Copilot CLI:

```bash
copilot plugin marketplace add steer-sh/steer
copilot plugin install steer@steer-marketplace
```

The plugin consists of several components:
* `steer` CLI executable
* `/steer`, `/steer-review`, `/steer-report`, `/auto-steer` and `/steer-setup` skills
* A session-start reminder hook when you should run `/steer-report`
* Claude Code-exclusive features (not currently possible in Codex, GitHub Copilot or Pi):
  * Graphical Review, Guard & Check Band (see below), drawn by Claude Code Mod
  * Custom Statusline for Claude Code

The Codex hook trust model is different from Claude Code. It requires you to approve new hooks. Approve the hooks during initial install, and the first new guard in each scope. Later guards shouldn't require new approval. Note you may need to restart Codex if you don't get the hook approval prompt.

Pi is also different. After setup or a new guard, run `/reload` or restart Pi. When Pi is started in a new project it will ask if you trust any project-level Steer extensions. Once you respond, run `/trust` to save this for future sessions in the project.

If you set Pi `codemode.mode` to `only`, your agent will have no access to the bash tool. Currently this will mean Steer will refuse all commits. If you set `codemode.mode` to `on` and run `/reload`, your agent retains bash access and Steer should function normally.

## Setup

```text
/steer-setup
```

After the installation step above, please run the `/steer-setup` skill. It helps you set up initial configuration such as which reviewer model to use. It then arms the commit gate for your agent in every repository and places `steer` at `~/.steer/bin/steer`. Optionally, you can add that directory to your `PATH` to run `steer` from your own shell.

Reviews can run through 5 different CLIs: `claude`, `codex`, `pi`, `copilot` or `agy` (Google Antigravity). They can also be run through any OpenAI-compatible chat-completions endpoint, such as OpenRouter, with an API key that you store with `steer reviewer key set` in your own terminal. The reviewer can be different from the agent that writes your code. Actually, in early testing this is a preferable setup (OpenAI reviewing Anthropic models, for example). By default, three reviewers run in parallel. Keep in mind that reviews do take time and they will use your CLI usage quota or API credits. If latency is too high, it's recommended to use a smaller model or use less reasoning effort. Good results are definitely possible using smaller models with low reasoning.

What reviewer model should you choose? As of December 2026, two good options with a mix of low-cost, speed and intelligence are **Sonnet 5.6 Low**, or **GPT-6.1-Terra Low**. These are also the default reviewers.

Due to the current state of `agy`, some workarounds are necessary. Reviewers run with Steer’s permission rules in a private home folder. One limitation is `agy` cannot limit file reads to the repository only. So it’s possible for `agy` to read a file outside the repo.

Github Copilot cannot run branch reviews. So set a different `branch_reviewer.provider` to use /steer-review

Each review transmits the commit message, the diff, and unchanged files that refer to the changed code to the reviewer. With `reviewer.final_say` set to `reviewer`, a ruling on an earlier finding also transmits your prompts from the session. The reviewer can also read other files in the repository with its own tools. Keep this in mind when it comes to storing secrets or anything else private in your repository.

If you use more than one CLI (Claude Code, GitHub Copilot, Codex and Pi), run `/steer-setup` in each. It registers the new agent and keeps your reviewer configuration.

## Usage

### Commit as usual

Nothing changes when committing repo changes. Once your agent makes a commit, it will be automatically reviewed and concerns raised on findings. Your CLI agent will check each finding against the code, fix what holds up, and send back a report on what it accepted and what it rejected. Steer will continue reviewing the commits until no accepted - non-nitpick - findings remain, or until 3 reviews in a row have blocked the commit. Change that number with `steer config set reviewer.rounds <1-10>`. 3 is the default because initial testing shows diminishing returns after this amount. For one final review that advises but does not block, you can optionally run `steer config set reviewer.final_review on`.

*Who decides.* By default your agent rules on each finding, which fits an author model at least as strong as the reviewer. If the reviewer is the stronger model, for example a local model that writes the code and a frontier model that reviews it, run `steer config set reviewer.final_say reviewer`. The commit then stays blocked until each BLOCKING or SUBSTANTIVE finding is fixed or withdrawn. The agent can refuse a finding once, with evidence, and a reviewer rules on that refusal. The block limit still applies, and Steer names the findings that are open when it is reached. In this mode the reviewer also receives your prompts from the session.

*Graphical Bands*. Using Claude Code Mods, Steer now displays a uniquely-styled band on both terminal and Desktop. The band shows the status of the commit review, as well as a visual notification when a check or guard fix is triggered. Finally, there is a Sleep button to pause the check/guard for 5 min.

<p align="center">
  <img src="docs/review-band-desktop.png" width="900" alt="Steer's review band in the Claude Code Desktop app: round 2 of 4, Steer holds the commit while 3 runs read the diff">
</p>
<p align="center">
  <img src="docs/review-band-terminal.png" width="900" alt="Steer's review band in the Claude Code Terminal app: round 2 of 4, Steer holds the commit while 3 runs read the diff">
</p>

Commits where every changed file is prose (`.md`, `.txt` and similar), or binary are skipped. `CLAUDE.md` and `AGENTS.md` are exceptions to the prose rule.

### Run `/steer-review`

Commit reviews can miss certain defects that are only visible when viewing the entire repo and branch. To resolve this gap, `/steer-review` is now available to review an entire branch before merging.

Your agent will check each finding returned from the reviewer in the same fashion as during commits, fixing accepted issues and recording its rulings for later use in `/steer-report`.

By default, the branch reviewer will run on the same model you are using for commit review with a single pass. However, the default reasoning has been set to `high` — poor results were found with low reasoning. It is also possible to set a completely different branch review model than commit review.

Branch review can now optionally be blocking, forcing a review. When your agent runs `gh pr create`, and the branch has more than one commit, it is blocked until a single branch review is recorded. The agent is instructed to run `/steer-review` and try again. This is off by default and is toggleable from `steer dashboard` or `steer config set branch_reviewer.before_pr on`.

### Run `/steer-report`

Steer reviews and decisions are stored locally under `~/.steer/state`. Run `/steer-report` in your CLI agent to read that data, as well as your session history. This triggers a conversation with your agent to check review findings, corrections and failed commands.

For each recurring problem, `/steer-report` proposes a repository check, a guard, a reviewed rule, an instruction, or no change. It will also record if you decline a fix and will highlight if the problem grows afterwards.


* A repository check runs `./check.sh` at the end of each agent turn, once you adopt the repository.
* Guards check tool calls before they run and tell the agent how to correct a violation. Guards are written in Python so they are easy for a human to inspect. This also means Python3 in your environment is required for them to run.
* A reviewed rule is an instruction that is additionally enforced by the commit reviewer. It is an optimal option when you cannot use a deterministic fix, and the problem is visible in a commit diff -- such as "API handlers must check the caller's permissions". Your agent reads the rule, and the reviewer gets the same rule. A violation blocks the commit.
* An instruction is a prompt-level fix. Some fixes cannot be deterministic, so instruction is a fallback method.

Steer measures the frequency of the problems you fix using before/after stats. Later reports will also audit each fix by examining each instance of blocks - were they legitimate blocks or in error? If they were in error, Steer will suggest modifications so the fix is as effective as possible.

You can inspect and change your setup from the terminal using `steer dashboard`. This is an interactive TUI for arming repos, browsing problems, toggling review settings, viewing diagnostics and more.

```bash
steer dashboard     # interactive TUI to inspect Steer operations and set options
steer status        # whether your Steer installation is healthy, and steps to take if it is not
```

### Run `/auto-steer`
**Experimental New Feature**: `/auto-steer` runs the same report as `/steer-report`. But instead of proposing new fixes, or changes to your existing fixes - `/auto-steer` implements all the changes autonomously. You will be given a summary report of all actions taken at the end of the run. If there are any further actions required, you will be notified at that point. `/auto-steer` doesn't ever commit files without your consent.

The intention of `/auto-steer` is similar to auto-permissions mode in agent CLIs -- it removes the friction of decision-making from the user unless completely necessary. `/auto-steer` is completely optional, so if you want to be involved in every decision continue to use `/steer-report` instead.

## Add a rule yourself

The `/steer` skill creates a new rule using the most appropriate fix type: a repo check, a guard, a reviewed rule or an instruction. For example:

```text
/steer never use bare python in shell commands | use python3 instead
```

Guard commands default to project scope and register with Claude Code/Codex/Pi/Copilot. Use `--scope global` or `--harness <claude-code|codex|pi|copilot>` to change scope or target CLI as needed.

To remove a custom guard - you can ask your agent to do so, or run `steer guard remove <hook-name>`.

Steer ships with self-protection on by default. It blocks your agent from changing Steer files, turning Steer hooks off, or removing Steer configuration entries. Other edits to your config that do not modify the Steer's entries are allowed to pass. It is intended to stop careless agent changes, not necessarily adversarial agents. `~/.steer/bin/steer config set protection.self off` turns off self-protection. You need to run this - agents cannot.

## Other setups

- **One repository only:** run `steer commit-gate install --harness <claude-code|codex|pi|copilot> --scope project` in that repository instead of the global gate that setup installs.

## Update

Claude Code and Codex can auto-update plugins periodically depending on your settings. To manually update instead, follow these steps:

For Claude Code:

```bash
claude plugin marketplace update steer-marketplace
claude plugin update steer@steer-marketplace
```

For Codex:

```bash
codex plugin marketplace upgrade steer-marketplace
```

For Pi:

```bash
pi update git:github.com/steer-sh/steer
```

For Copilot CLI:

```bash
copilot plugin marketplace update steer-marketplace
copilot plugin update steer@steer-marketplace
```

`steer --version` names the build you run, with its commit and build date.

If either a manual or automatic update fails to update the binary properly, you can run `scripts/steer bin install`.

## Uninstall

Uninstall Steer as you would any other plugin from within your agent interfaces or using these commands:

```bash
claude plugin uninstall steer@steer-marketplace
codex plugin remove steer@steer-marketplace
pi remove git:github.com/steer-sh/steer
copilot plugin uninstall steer@steer-marketplace
```
However, to uninstall the hooks that Steer requires to function - please additionally run:

```bash
~/.steer/bin/steer uninstall          # dry-run view of what it will remove
~/.steer/bin/steer uninstall --apply
```

If you want to uninstall on only one CLI you can also do that with `~/.steer/bin/steer uninstall --harness <claude-code|codex|pi|copilot>`.

Your local data in `~/.steer` including ledgers, guards and settings is not removed in case you reinstall. You can add `--purge` to the above command if you want it fully removed.

## Development and reference

Build the CLI from the cli subfolder using `./build.sh`, then run the standard checks from the repository root against that build:

```bash
STEER_BIN="$PWD/scripts/steer" ./check.sh
```

This checks Go formatting, builds the CLI, runs vet, and runs the tests. `./check-full.sh` also runs the slower model-backed skill-generation tests. NOTE - These will require you to be logged-in and auth'd on Claude Code and Codex, and they will use significant quota or API credits.

- [Contributing](CONTRIBUTING.md): how to contribute
- [Architecture](ARCHITECTURE.md): detailed architecture design and invariants.
- [Project map](CLAUDE.md): intended as a roadmap for your agent to navigate the repo.
- [Guard skill](skills/steer/SKILL.md): core rule generation and installation workflow.
- [Branch review skill](skills/steer-review/SKILL.md): complete branch review and ruling workflow.
- [Report skill](skills/steer-report/SKILL.md): evidence review, audit and the fix workflow.
- [Auto skill](skills/auto-steer/SKILL.md): the auto-report pass with a decision policy instead of user questions.
- `steer <command> --help`: CLI command options
