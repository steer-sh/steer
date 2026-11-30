// The verdict `steer status` leads with: one answer over everything the installation
// needs, and the issues behind it. The text view, --json and the startup notice read
// the same issues.

package status

import (
	"fmt"
	"sort"
	"strings"

	"github.com/steer-sh/steer-cli/internal/builtinguard/policy"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/gate/reviewers"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/mods"
	"github.com/steer-sh/steer-cli/internal/steerbin"
)

// Verdicts. Healthy covers installation and configuration; it does not promise that a
// future review or hook run succeeds.
const (
	VerdictHealthy   = "healthy"
	VerdictAttention = "needs-attention"
	VerdictUnchecked = "could-not-check"
)

// Issue severities. Attention is a known problem, unchecked a required reading Steer
// could not make, and info a fact that leaves the verdict alone.
const (
	SeverityAttention = "attention"
	SeverityUnchecked = "unchecked"
	SeverityInfo      = "info"
)

// Issue is one thing a reader of the verdict needs to know.
type Issue struct {
	Severity string   `json:"severity"`
	Title    string   `json:"title"`
	Detail   []string `json:"detail,omitempty"`
	// Fix is the action that clears the issue: a command or an instruction, "" when
	// there is none. A renderer prints it whole, so a command stays copyable.
	Fix string `json:"fix,omitempty"`
}

// Health is the verdict and what stands behind it.
type Health struct {
	Verdict string `json:"verdict"`
	Version string `json:"version"`
	// Headline is the first line a reader sees.
	Headline string `json:"headline"`
	// Ready names what the verdict covers on this machine.
	Ready  []string `json:"ready"`
	Issues []Issue  `json:"issues"`
	// Note is a fact that needs no action, "" when there is none.
	Note string `json:"note,omitempty"`
}

// HealthOf derives the verdict from a snapshot.
func HealthOf(s *SystemStatus, probe reviewers.Probe) Health {
	readiness := ReadinessOf(s, probe)
	running, hooks := s.Posture.Builds.Running, s.Posture.Builds.Hooks
	h := Health{Version: running.Label(), Ready: []string{}, Issues: []Issue{}, Note: readiness.Note}
	for _, step := range readiness.Steps {
		h.Issues = append(h.Issues, Issue{Severity: SeverityAttention, Title: capitalize(step.Title), Fix: step.Fix})
	}
	if probe.State == reviewers.ProbeUnknown {
		h.Issues = append(h.Issues, Issue{Severity: SeverityUnchecked,
			Title: fmt.Sprintf("Steer could not check the reviewer %q", probe.Provider)})
	}
	h.Issues = append(h.Issues, trustIssues(s)...)
	stale, folded, deferred := staleIssues(s)
	h.Issues = append(h.Issues, stale...)
	h.Issues = append(h.Issues, guardIssues(s)...)
	h.Issues = append(h.Issues, protectionIssues(s.Posture.Protection, folded)...)
	h.Issues = append(h.Issues, builtinIssues(beforePRName, policy.BeforePR.HookName, s.Posture.BeforePR, folded)...)
	h.Issues = append(h.Issues, ruleIssues(s.Posture.Rules, s.Posture.Masters)...)
	h.Issues = append(h.Issues, checkIssues(s.Checks)...)
	for _, p := range s.StoreProblems {
		h.Issues = append(h.Issues, Issue{Severity: SeverityAttention,
			Title: "Steer cannot read the " + p.Scope + " guard list: " + p.Error,
			Fix:   "edit the entry named above; the guards already installed keep running"})
	}
	if s.LegacyTeamLockfile != "" {
		h.Issues = append(h.Issues, Issue{Severity: SeverityAttention,
			Title:  LegacyLockfileTitle(s.LegacyTeamLockfile),
			Detail: []string{LegacyLockfileWhy},
			Fix:    LegacyLockfileFix})
	}
	h.Issues = append(h.Issues, modIssues(s)...)
	if s.PiCodemodeOnly.Path != "" {
		h.Issues = append(h.Issues, piCodemodeOnlyIssue(s.PiCodemodeOnly))
	}
	builds := BuildIssues(s.Posture.Plugins, hooks, running)
	for i := range builds {
		if deferred != "" && strings.HasPrefix(builds[i].Title, hooksBehindPrefix) {
			builds[i].Detail = append(builds[i].Detail, "Also updates: "+deferred)
		}
	}
	h.Issues = append(h.Issues, builds...)
	if !hooks.Known() && len(hookRows(s)) > 0 {
		h.Issues = append(h.Issues, Issue{Severity: SeverityUnchecked, Title: "Steer could not read the build the hooks run"})
	}
	// A channel that is registered yet unconfirmed, with no step of its own, must not
	// leave a healthy verdict behind it.
	if !readiness.Reviewing && len(readiness.Steps) == 0 {
		h.Issues = append(h.Issues, Issue{Severity: SeverityUnchecked, Title: readiness.Headline})
	}

	h.Verdict = VerdictHealthy
	for _, issue := range h.Issues {
		switch issue.Severity {
		case SeverityAttention:
			h.Verdict = VerdictAttention
		case SeverityUnchecked:
			if h.Verdict == VerdictHealthy {
				h.Verdict = VerdictUnchecked
			}
		}
	}
	sort.SliceStable(h.Issues, func(i, j int) bool {
		return issueOrder(h.Issues[i]) < issueOrder(h.Issues[j])
	})
	h.Headline = headline(h, buildsDiffer(builds))
	if h.Verdict == VerdictHealthy {
		h.Ready = readyLines(s, readiness, buildsAgree(s.Posture.Plugins, hooks))
	}
	return h
}

// piCodemodeOnlyIssue phrases a Pi settings file whose codemode "only" mode leaves
// the armed commit gate no commit to accept.
func piCodemodeOnlyIssue(c PiCodemodeOnly) Issue {
	var removes []string
	for _, scope := range c.Scopes {
		removes = append(removes, "steer commit-gate remove --harness pi --scope "+scope)
	}
	return Issue{Severity: SeverityAttention,
		Title: `Pi cannot commit through its armed commit gate while codemode is active: codemode.mode is "only"`,
		Detail: []string{c.Path + " hides Pi's top-level bash tool while codemode is active, and " +
			"the gate refuses a commit made inside a codemode script."},
		Fix: `set codemode.mode to "on" in ` + c.Path + " and keep bash among Pi's startup tools, " +
			"or remove the gate with " + strings.Join(removes, " and ") +
			"; then run /reload in each open Pi session"}
}

// LegacyLockfileTitle, LegacyLockfileWhy and LegacyLockfileFix phrase a leftover
// steer-team.lock.json for the text view and the dashboard.
func LegacyLockfileTitle(path string) string {
	return "Steer no longer installs guards from " + path
}

const (
	LegacyLockfileWhy = "A clone runs only the guards committed in the repository, through the runner " +
		"Steer builds from them, and the file can hold guards, or versions of them, that those lack."
	LegacyLockfileFix = "register each guard you want in the project, commit the guards with the rebuilt " +
		"runner, then delete the file"
)

// Stale runner repair kinds. A stale reading compares the runner with this binary by
// inequality, so the repair follows the running CLI against the hooks' build.
const (
	// StaleRebuild rebuilds the scope's runner from this CLI.
	StaleRebuild = "rebuild"
	// StaleInstall installs a newer build, which rebuilds the global runners too.
	StaleInstall = "install"
	// StaleUnjudged is a CLI behind the hooks' build: a rebuild from it moves the
	// runner backward, so only the stable executable can judge.
	StaleUnjudged = "unjudged"
)

// StaleRepair is what clears a stale runner in one scope, and the command that does it.
type StaleRepair struct {
	Kind string
	Fix  string
	// Plugin is an install from the newest plugin copy ahead of the hooks, not from
	// this CLI.
	Plugin bool
}

// StaleRepairOf names the repair for a stale runner in scope. A CLI ahead of the hooks,
// or one no order relates to them, installs for the global scope, from the newest
// plugin copy ahead of the hooks when there is one; a project runner keeps its rebuild,
// because bin install leaves it alone.
func StaleRepairOf(s *SystemStatus, scope string) StaleRepair {
	switch s.Posture.Builds.CLIToHooks() {
	case BuildOlder:
		return StaleRepair{Kind: StaleUnjudged, Fix: stableCommand("status")}
	case BuildNewer, BuildUnordered, BuildConflict:
		if scope != harness.GlobalScope {
			break
		}
		if p := NewestAhead(s.Posture.Plugins, s.Posture.Builds.Hooks); p.Path != "" {
			return StaleRepair{Kind: StaleInstall, Fix: p.BinInstallCommand(), Plugin: true}
		}
		return StaleRepair{Kind: StaleInstall, Fix: runningCommand("bin install")}
	}
	return StaleRepair{Kind: StaleRebuild, Fix: RebuildRepair(s.Posture.Masters, scope)}
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// issueOrder puts the install first, because a rebuild run before it embeds the old
// runtime, then the rest by severity.
func issueOrder(issue Issue) int {
	switch {
	case strings.HasPrefix(issue.Title, hooksBehindPrefix):
		return 0
	case issue.Severity == SeverityAttention:
		return 1
	case issue.Severity == SeverityUnchecked:
		return 2
	}
	return 3
}

func headline(h Health, differ bool) string {
	state := "healthy"
	switch {
	case h.Verdict == VerdictAttention:
		state = "needs attention"
	case h.Verdict == VerdictUnchecked:
		state = "could not check everything"
	case differ:
		state = "configuration healthy; builds differ"
	}
	return "steer " + h.Version + " — " + state
}

// buildsDiffer reports a build difference among the info issues.
func buildsDiffer(issues []Issue) bool {
	for _, issue := range issues {
		if issue.Severity == SeverityInfo && issue.Title == buildsDifferTitle {
			return true
		}
	}
	return false
}

// buildsAgree reports at least one active plugin copy, all on the hooks' build.
func buildsAgree(plugins []PluginCopy, hooks BuildIdentity) bool {
	for _, p := range plugins {
		if p.CompareToHooks(hooks) != BuildSame {
			return false
		}
	}
	return len(plugins) > 0
}

// readyLines names what a healthy verdict covers here.
func readyLines(s *SystemStatus, r Readiness, agree bool) []string {
	var parts []string
	if r.Reviewing {
		parts = append(parts, "Commit review")
	}
	for _, m := range s.Posture.Masters {
		if m.State == MasterCurrent {
			parts = append(parts, "guards")
			break
		}
	}
	if s.Checks.Armed() {
		parts = append(parts, "repository checks")
	}
	out := []string{}
	switch len(parts) {
	case 0:
	case 1:
		out = append(out, parts[0]+" is ready.")
	case 2:
		out = append(out, parts[0]+" and "+parts[1]+" are ready.")
	default:
		out = append(out, strings.Join(parts[:len(parts)-1], ", ")+" and "+parts[len(parts)-1]+" are ready.")
	}
	if s.Posture.Protection.State == ProtectionOn {
		out = append(out, "Self-protection is on.")
	}
	if agree {
		out = append(out, "Hooks and plugins run the same build.")
	}
	return out
}

const (
	buildsDifferTitle = "Builds differ"
	hooksBehindPrefix = "Hooks are behind "
)

// BuildIssues compares the active plugin copies with the hooks' build, and names the
// running CLI when it differs. An issue with a direction names the one action; a
// difference involving a development build offers none.
func BuildIssues(plugins []PluginCopy, hooks, running BuildIdentity) []Issue {
	var out []Issue
	var differ []string
	newest := NewestAhead(plugins, hooks)
	for _, p := range plugins {
		label := HarnessLabel(p.Harness)
		own := BuildIdentity{Version: p.Version, Commit: p.Commit}
		pair := []string{"Hooks: " + hooks.DetailLabel(), label + " plugin: " + own.DetailLabel()}
		switch p.CompareToHooks(hooks) {
		case BuildNewer:
			// An install from a lesser copy would move the hooks backward after this one.
			if p.Path != newest.Path {
				continue
			}
			out = append(out, Issue{Severity: SeverityAttention, Title: hooksBehindPrefix + "the " + label + " plugin",
				Detail: pair, Fix: p.BinInstallCommand()})
		case BuildOlder:
			out = append(out, Issue{Severity: SeverityAttention, Title: "The " + label + " plugin is behind the hooks",
				Detail: pair, Fix: "update the Steer plugin in " + label})
		case BuildConflict:
			out = append(out, Issue{Severity: SeverityAttention,
				Title:  fmt.Sprintf("Release identity conflict: %s names two commits", hooks.Version),
				Detail: pair, Fix: "reinstall the published release of the Steer plugin in " + label})
		case BuildUnknown:
			out = append(out, Issue{Severity: SeverityUnchecked,
				Title:  "Steer could not read the " + label + " plugin's build",
				Detail: []string{p.Path}})
		case BuildUnordered:
			differ = append(differ, label+" plugin: "+own.DetailLabel())
		}
	}
	runningDiffers := running.Known() && hooks.Known() && running != hooks
	if len(differ) > 0 || runningDiffers {
		lines := []string{}
		if runningDiffers {
			lines = append(lines, "CLI: "+running.DetailLabel())
		}
		lines = append(lines, "Hooks: "+hooks.DetailLabel())
		lines = append(lines, differ...)
		out = append(out, Issue{Severity: SeverityInfo, Title: buildsDifferTitle, Detail: lines})
	}
	return out
}

// NewestAhead is the plugin copy with the highest version among those ahead of the hooks,
// the zero copy when none is.
func NewestAhead(plugins []PluginCopy, hooks BuildIdentity) PluginCopy {
	var best PluginCopy
	for _, p := range plugins {
		if p.CompareToHooks(hooks) != BuildNewer {
			continue
		}
		if best.Path == "" || p.CompareToHooks(BuildIdentity{Version: best.Version, Commit: best.Commit}) == BuildNewer {
			best = p
		}
	}
	return best
}

// hookRow is one registered hook whose approval the harness reviews.
type hookRow struct {
	what, harness, scope, trust string
}

func hookRows(s *SystemStatus) []hookRow {
	var rows []hookRow
	for _, a := range s.Posture.CommitGate {
		if a.Registered {
			rows = append(rows, hookRow{"commit review", a.Harness, a.Scope, a.Trust})
		}
	}
	for _, a := range s.Posture.Resolver {
		if a.Registered {
			rows = append(rows, hookRow{"review-outcome reader", a.Harness, a.Scope, a.Trust})
		}
	}
	for _, m := range s.Posture.Masters {
		if m.Path != "" && !m.Detached() {
			rows = append(rows, hookRow{"guards", m.Harness, m.Scope, m.Trust})
		}
	}
	for _, a := range s.Checks.Runner {
		if a.Registered {
			rows = append(rows, hookRow{"check runner", a.Harness, a.Scope, a.Trust})
		}
	}
	return rows
}

// trustIssues groups hook approval problems per harness and scope, because one visit to
// /hooks, or one Pi /reload, clears them together.
func trustIssues(s *SystemStatus) []Issue {
	type group struct{ harness, scope, trust string }
	whats := map[group][]string{}
	var order []group
	for _, row := range hookRows(s) {
		// Pi's state is unknown only when the load records cannot be read, which no
		// Pi step clears.
		if harness.ID(row.harness) == harness.Pi && row.trust == TrustUnknown {
			continue
		}
		switch row.trust {
		case TrustMissing, TrustModified, TrustUnknown, TrustRecordPresent, TrustDisabled, TrustHooksOff:
		default:
			continue
		}
		// ReadinessOf already raises a known-off gate and reader with their repairs.
		off := row.trust == TrustDisabled || row.trust == TrustHooksOff
		if off && (row.what == "commit review" || row.what == "review-outcome reader") {
			continue
		}
		key := group{row.harness, row.scope, row.trust}
		if _, seen := whats[key]; !seen {
			order = append(order, key)
		}
		whats[key] = append(whats[key], row.what)
	}
	var out []Issue
	for _, key := range order {
		label := HarnessLabel(key.harness)
		where := label + " " + key.scope
		covers := strings.Join(whats[key], ", ")
		step, _ := TrustStep(key.harness, key.trust, "")
		if harness.ID(key.harness) == harness.Pi {
			out = append(out, Issue{Severity: SeverityAttention, Title: where + " extensions are not running: " + covers,
				Detail: []string{TrustPhrase(key.harness, key.trust)}, Fix: step.Fix})
			continue
		}
		switch key.trust {
		case TrustMissing:
			out = append(out, Issue{Severity: SeverityAttention, Title: where + " hooks need approval",
				Detail: []string{"Hooks: " + covers}, Fix: "Open /hooks in " + label + " and approve Steer's hooks."})
		case TrustModified:
			out = append(out, Issue{Severity: SeverityAttention, Title: label + " hook approval needs checking",
				Detail: []string{"Steer's computed hash differs from " + label + "'s saved approval: " + covers},
				Fix:    "Open /hooks in " + label + "; approve any handlers marked for review."})
		case TrustDisabled, TrustHooksOff:
			out = append(out, Issue{Severity: SeverityAttention, Title: where + " hooks are turned off: " + covers, Fix: step.Fix})
		default:
			out = append(out, Issue{Severity: SeverityUnchecked, Title: "Steer could not check " + where + " hook approval",
				Detail: []string{"Hooks: " + covers}, Fix: "Inspect /hooks in " + label + "."})
		}
	}
	return out
}

// staleIssues reports the stale guard runners, one issue per scope, and whether it
// folded each outdated built-in guard (self-protection, the before-PR review gate) into
// its own issue. The repair follows the
// running CLI against the hooks' build: ahead, bin install; unordered, bin install with
// its condition; behind, the stable executable's own status. A project runner keeps its
// rebuild except behind, since bin install leaves it alone. While a plugin copy is ahead
// of the hooks, its install covers the global readings, which come back as deferred.
func staleIssues(s *SystemStatus) (out []Issue, folded bool, deferred string) {
	byScope := map[string][]string{}
	var scopes []string
	for _, m := range s.Posture.Masters {
		if !m.Stale() {
			continue
		}
		if _, seen := byScope[m.Scope]; !seen {
			scopes = append(scopes, m.Scope)
		}
		byScope[m.Scope] = append(byScope[m.Scope], HarnessLabel(m.Harness))
	}
	runners := func(scope string) string {
		noun := " guard runner"
		if len(byScope[scope]) > 1 {
			noun += "s"
		}
		return joinAnd(byScope[scope]) + " " + scope + noun
	}
	var outdatedGuards []string
	for _, g := range []struct {
		name    string
		reading ProtectionReading
	}{{protectionName, s.Posture.Protection}, {beforePRName, s.Posture.BeforePR}} {
		if g.reading.State == ProtectionOutdated {
			outdatedGuards = append(outdatedGuards, g.name)
		}
	}
	outdated := len(outdatedGuards) > 0
	covered := func(scopes ...string) string {
		var parts []string
		for _, scope := range scopes {
			if len(byScope[scope]) > 0 {
				parts = append(parts, runners(scope))
			}
		}
		parts = append(parts, outdatedGuards...)
		return strings.Join(parts, "; ")
	}
	global := StaleRepairOf(s, harness.GlobalScope)
	switch global.Kind {
	case StaleUnjudged:
		if what := covered(scopes...); what != "" {
			return []Issue{{Severity: SeverityUnchecked,
				Title:  "This CLI is behind the hooks' build, so it cannot judge what they run",
				Detail: []string{"Differs from this CLI's build: " + what}, Fix: global.Fix}}, outdated, ""
		}
		return nil, false, ""
	case StaleInstall:
		what := covered(harness.GlobalScope)
		if NewestAhead(s.Posture.Plugins, s.Posture.Builds.Hooks).Path != "" {
			deferred = what
		} else if what != "" {
			issue := Issue{Severity: SeverityAttention, Title: hooksBehindPrefix + "this CLI",
				Detail: []string{"Out of date: " + what}, Fix: global.Fix}
			if s.Posture.Builds.CLIToHooks() != BuildNewer {
				issue.Title = "Hooks run another build than this CLI"
				issue.Detail = []string{"Differs from this CLI's build: " + what,
					"Install only if this CLI's build should replace the hooks' build."}
			}
			out = append(out, issue)
		}
		folded = outdated
		delete(byScope, harness.GlobalScope)
	}
	for _, scope := range scopes {
		if len(byScope[scope]) == 0 {
			continue
		}
		verb := " is out of date"
		if len(byScope[scope]) > 1 {
			verb = " are out of date"
		}
		out = append(out, Issue{Severity: SeverityAttention, Title: runners(scope) + verb,
			Fix: StaleRepairOf(s, scope).Fix})
	}
	return out, folded, deferred
}

// stableCommand names a steer command run by the stable executable the hooks run.
func stableCommand(args string) string {
	path, err := steerbin.Path()
	if err != nil {
		return ""
	}
	return steerbin.Quote(path) + " " + args
}

// runningCommand names a steer command run by this process's own executable, which a
// bare steer on PATH may not resolve to.
func runningCommand(args string) string {
	path, err := steerbin.Running()
	if err != nil {
		return "steer " + args
	}
	return steerbin.Quote(path) + " " + args
}

// joinAnd lists items as prose: "a", "a and b", "a, b and c".
func joinAnd(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// guardIssues reports guard runners that do not run what the store holds. A row for an
// optional harness counts only where it registers a runner.
func guardIssues(s *SystemStatus) []Issue {
	var out []Issue
	for _, m := range RunnersWithoutInterpreter(s.Posture.Masters, s.Posture.GuardInterpreter) {
		out = append(out, Issue{Severity: SeverityAttention,
			Title:  "Guards may allow every call: " + GuardInterpreter + " is not on this PATH",
			Detail: []string{HarnessLabel(m.Harness) + " " + m.Scope + ": " + m.Path},
			Fix:    "install Python 3, then run: steer status"})
		break
	}
	for _, m := range s.Posture.Masters {
		label := HarnessLabel(m.Harness) + " " + m.Scope
		switch {
		case m.Detached():
			if !m.Unarmed() {
				out = append(out, Issue{Severity: SeverityAttention, Title: label + " runs none of this scope's guards",
					Fix: DetachedRepair(s.Posture.Masters, m.Scope)})
			}
		case m.Stale():
			// staleIssues reports it.
		case m.SourcesDrifted() && m.Sources.StampsOnly():
			out = append(out, Issue{Severity: SeverityAttention,
				Title: label + " guard runner reports an old rule or identity for a guard", Fix: RebuildRepair(s.Posture.Masters, m.Scope)})
		case m.SourcesDrifted():
			out = append(out, Issue{Severity: SeverityAttention,
				Title: label + " guard runner carries an old copy of an edited guard", Fix: RebuildRepair(s.Posture.Masters, m.Scope)})
		case m.Sources != nil && m.Sources.State == claude.ComparisonUnavailable:
			out = append(out, Issue{Severity: SeverityUnchecked,
				Title: "Steer could not compare the " + label + " guard runner with its guard files", Detail: []string{m.Sources.Reason}})
		}
	}
	return out
}

func ruleIssues(rows []RulesPresence, masters []MasterRuntime) []Issue {
	var out []Issue
	for _, r := range rows {
		label := HarnessLabel(r.Harness) + " " + r.Scope
		switch r.State {
		case RulesDrifted:
			out = append(out, Issue{Severity: SeverityAttention, Title: label + " instructions do not match Steer's rules",
				Fix: RulesRepair(rows, masters, r.Scope)})
		case RulesUnknown:
			out = append(out, Issue{Severity: SeverityUnchecked, Title: "Steer could not read the " + label + " instructions",
				Detail: []string{r.Path}})
		}
	}
	return out
}

func checkIssues(c CheckTier) []Issue {
	var out []Issue
	if c.Error != "" {
		out = append(out, Issue{Severity: SeverityUnchecked, Title: "Steer could not read this repository's checks",
			Detail: []string{c.Error}})
	}
	for _, row := range c.Checks {
		if issue, ok := RetiredCheckIssue(row); ok {
			out = append(out, issue)
		}
	}
	if c.Manifest && !c.Adopted {
		out = append(out, Issue{Severity: SeverityInfo, Title: "This repository declares checks that this machine has not adopted",
			Fix: "steer check adopt"})
	}
	if !c.Adopted {
		return out
	}
	if !c.Armed() {
		out = append(out, Issue{Severity: SeverityAttention, Title: "This repository's checks are adopted, but no harness runs them",
			Detail: []string{"For Codex or Pi, use --harness codex or --harness pi."}, Fix: "steer check install --harness claude-code"})
	}
	for _, row := range c.Checks {
		if _, retired := RetiredCheckIssue(row); retired {
			continue
		}
		if row.Validation == ValidationNone {
			out = append(out, Issue{Severity: SeverityAttention, Title: "The check " + row.ID + " has no passing validation on this machine",
				Detail: []string{"Nothing here shows it fails on the problem it names, so a passing run proves nothing about it."},
				Fix:    "steer check test " + row.ID})
		}
		if issue, ok := StaleCheckIssue(row); ok {
			out = append(out, issue)
		}
	}
	for _, a := range c.Runner {
		if !a.Registered {
			continue
		}
		label := HarnessLabel(a.Harness) + " " + a.Scope + " check runner: "
		if step, ok := RunnerTimeoutStep(a); ok {
			out = append(out, Issue{Severity: SeverityAttention, Title: label + step.Title, Fix: step.Fix})
		}
		if step, ok := CommandStep(a.Resolvable); ok {
			out = append(out, Issue{Severity: SeverityAttention, Title: label + step.Title, Fix: step.Fix})
		}
	}
	if c.LatestRun != nil && c.LatestRun.IntegrationFailure {
		out = append(out, Issue{Severity: SeverityAttention, Title: "A declared check did not report a pass in the last run, although check.sh exited cleanly",
			Detail: c.LatestRun.Missing, Fix: "steer check list"})
	}
	return out
}

// modIssues reports Claude Code mods. A mod that handles tool calls is the operator's
// own choice, so it is disclosed and leaves the verdict alone; a mod nobody inspected is
// an unanswered question.
func modIssues(s *SystemStatus) []Issue {
	registered := false
	for _, row := range hookRows(s) {
		registered = registered || row.harness == string(harness.ClaudeCode)
	}
	if !registered {
		return nil
	}
	var out []Issue
	for _, m := range s.Posture.Mods {
		switch m.State {
		case mods.StateToolHooks:
			out = append(out, Issue{Severity: SeverityInfo,
				Title: fmt.Sprintf("Claude Code mod %s handles %s, so it can skip or override Steer's hooks", m.ID, strings.Join(m.Handlers, ", "))})
		case mods.StateUninspected, mods.StateStale, mods.StateFailed:
			out = append(out, Issue{Severity: SeverityUnchecked,
				Title: fmt.Sprintf("Claude Code mod %s is %s, so whether it can skip Steer's hooks is unknown", m.ID, modStatePhrase(m.State)),
				Fix:   "steer mods inspect"})
		}
	}
	return out
}
