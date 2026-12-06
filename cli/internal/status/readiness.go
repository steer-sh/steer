package status

import (
	"fmt"
	"strings"

	"github.com/steer-sh/steer-cli/internal/apikey"
	"github.com/steer-sh/steer-cli/internal/gate/reviewers"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/mods"
)

// A Step is one condition that must hold before a commit is reviewed, named with the
// command that makes it hold. Registration is the first of four states, not the last:
// the configuration names the command, the harness trusts it, the reviewer CLI
// resolves, and a review is finally observed. A reader is told what remains, never
// that the gate is armed while a step is still open.
type Step struct {
	// Title names what is not yet true.
	Title string
	// Fix is the command that clears the step, or "" when only the operator can.
	Fix string
}

// ReviewerStep reports the reviewer as a missing step. A probe that checked
// nothing raises none: an unknown provider is not a claim of absence. A probe naming
// no executable and no unset setting is the caller's report that the provider itself
// does not resolve, so it names the setting rather than an install.
func ReviewerStep(p reviewers.Probe) (Step, bool) {
	if p.State != reviewers.ProbeMissing {
		return Step{}, false
	}
	providers := "<" + strings.Join(reviewers.ProviderNames(), "|") + ">"
	switch p.Unset {
	case reviewers.UnsetKey:
		return Step{
			Title: "the reviewer API key is not found here, so every review ends no_key",
			Fix:   apikey.SetCommand + " (in your own terminal), or steer config set reviewer.api.key_env <VARIABLE>",
		}, true
	case "reviewer.api.base_url":
		return Step{
			Title: "the API reviewer has no usable base URL, so every review fails",
			Fix:   "steer config set reviewer.api.base_url <url>",
		}, true
	case "reviewer.model":
		return Step{
			Title: "the API reviewer has no model, so every review fails",
			Fix:   "steer config set reviewer.model <model>",
		}, true
	case "reviewer.api.tools":
		return Step{
			Title: "the API reviewer's tool mode is not one Steer knows, so every review fails",
			Fix:   "steer config set reviewer.api.tools <" + strings.Join(reviewers.ToolModes, "|") + ">",
		}, true
	}
	if p.Executable == "" {
		return Step{
			Title: fmt.Sprintf("the configured reviewer provider %q resolves to no reviewer, so every review fails", p.Provider),
			Fix:   "steer config set reviewer.provider " + providers,
		}, true
	}
	return Step{
		Title: fmt.Sprintf("the reviewer CLI %q does not resolve here, so every review fails", p.Executable),
		Fix:   fmt.Sprintf("put %s on PATH, or name another provider: steer config set reviewer.provider %s", p.Executable, providers),
	}, true
}

// CommandStep reports a registered command this process cannot resolve. The harness
// runs the tool anyway and reports nothing, so this line is the only place the
// failure is visible.
func CommandStep(resolvable string) (Step, bool) {
	if resolvable != ResolveMissing {
		return Step{}, false
	}
	return Step{
		Title: "the registered command does not resolve here — the hook is skipped silently",
		Fix:   "steer bin install",
	}, true
}

// GateTimeoutStep reports a commit-gate registration whose harness timeout is
// shorter than the one the reviewer timeout needs. The harness then stops a slow
// review, and the commit lands unreviewed with no message and no ledger row. A
// registration with no timeout, or an unknown need, raises none.
func GateTimeoutStep(a ScopeArming, need int) (Step, bool) {
	if !a.Registered || a.Timeout <= 0 || need <= 0 || a.Timeout >= need {
		return Step{}, false
	}
	return prefixHarness(Step{
		Title: fmt.Sprintf("the registered wall clock is %ds, and a review may take %ds, so a slow review is stopped and its commit lands unreviewed",
			a.Timeout, need),
		Fix: fmt.Sprintf("steer commit-gate install --harness %s --scope %s", a.Harness, a.Scope),
	}, a), true
}

// TrustStep reports a harness that reviews hook trust itself. Registration alone does
// not prove enforcement there, and only the operator can clear it.
func TrustStep(harnessID, trust, path string) (Step, bool) {
	switch trust {
	case TrustRecordPresent, TrustMissing, TrustUnknown, TrustModified, TrustDisabled, TrustHooksOff:
	default:
		return Step{}, false
	}
	step := Step{Title: fmt.Sprintf("%s has not confirmed it trusts this hook (%s)",
		HarnessLabel(harnessID), TrustPhrase(harnessID, trust))}
	switch harness.ID(harnessID) {
	case harness.Codex:
		step.Fix = "restart Codex and approve the definitions in /hooks"
		switch trust {
		case TrustDisabled:
			step.Fix = "turn the hook on in Codex /hooks"
		case TrustHooksOff:
			step.Fix = "turn the hooks feature on under [features] in Codex's config.toml"
		}
		if path != "" {
			step.Title += ": " + path
		}
	case harness.Pi:
		step.Title = fmt.Sprintf("Pi is not running this extension (%s)", TrustPhrase(harnessID, trust))
		step.Fix = "run /reload in each running Pi session, or start Pi again; in a project, trust it when Pi asks"
		switch trust {
		case TrustModified:
			step.Fix = "run /reload in each running Pi session, or start Pi again"
		case TrustDisabled:
			step.Fix = "trust this project in Pi (/trust), then /reload any Pi session already running here"
		}
		if path != "" {
			step.Title += ": " + path
		}
	}
	return step, true
}

// knownOffStep reports a hook config.toml is known to turn off. Unlike an unconfirmed
// trust state, the cause is known, so it is a setup problem with a repair.
func knownOffStep(a ScopeArming, what string) (Step, bool) {
	if a.Trust != TrustDisabled && a.Trust != TrustHooksOff {
		return Step{}, false
	}
	step, _ := TrustStep(a.Harness, a.Trust, "")
	step.Title = what + " is turned off"
	if a.Trust == TrustHooksOff {
		step.Title = TrustPhrase(a.Harness, TrustHooksOff) + ", including " + what
	}
	return prefixHarness(step, a), true
}

// HarnessLabel is the display name, falling back to the id an unregistered harness
// carries so a label never names an empty harness. Exported because the dashboard
// names a harness on every channel row and must spell it the way a step does.
func HarnessLabel(id string) string {
	if entry, ok := harness.Get(harness.ID(id)); ok {
		return entry.DisplayName
	}
	return id
}

// Readiness is the short answer a reader wants before any inventory: will a commit
// here be reviewed, and what stands in the way.
type Readiness struct {
	// Reviewing is true when at least one registration is enforcing and the reviewer
	// can run.
	Reviewing bool
	// Headline is the answer in one clause.
	Headline string
	// StepsLead introduces confirmed setup problems.
	StepsLead string
	// Steps are what remains, in the order a reader clears them.
	Steps []Step
	// Unverified holds trust diagnostics, which do not establish a broken setup.
	Unverified []string
	// Note is one further fact, "" when there is none — that no review has been
	// observed yet, which is not proof of breakage.
	Note string
}

// PiLoadedSessions qualifies an enforcing Pi channel at scope. A load record says which
// bytes the newest Pi session start ran; a Pi process that imported earlier keeps those
// bytes across /new and /resume until /reload or a restart, and a process that does not
// trust the project loads no project extension.
func PiLoadedSessions(scope string) string {
	if scope == harness.ProjectScope {
		return "(in Pi processes that trust this project and started, or reloaded with /reload, since its extension last changed)"
	}
	return "(in Pi processes started, or sessions reloaded with /reload, since its extension last changed)"
}

// ReadinessOf separates setup failures from trust that the snapshot cannot verify.
func ReadinessOf(s *SystemStatus, probe reviewers.Probe) Readiness {
	r := Readiness{}
	reviewerStep, reviewerMissing := ReviewerStep(probe)
	if reviewerMissing {
		r.Steps = append(r.Steps, reviewerStep)
	}
	var enforcing, observedUnverified []string
	namedObserved := map[string]bool{}
	registered := false
	observed := false
	unknownTrust := false
	for _, a := range s.Posture.CommitGate {
		if !a.Registered {
			continue
		}
		registered = true
		if a.Observed > 0 {
			observed = true
		}
		open := false
		if !a.Effective {
			r.Steps = append(r.Steps, Step{
				Title: fmt.Sprintf("the %s %s-scope registration is inert — it runs for no commit",
					HarnessLabel(a.Harness), a.Scope),
				Fix: fmt.Sprintf("steer commit-gate install --harness %s --scope %s", a.Harness, a.Scope),
			})
			open = true
		}
		if step, ok := CommandStep(a.Resolvable); ok {
			r.Steps = append(r.Steps, prefixHarness(step, a))
			open = true
		}
		// A short wall clock still reviews every fast commit, so it leaves the
		// registration enforcing and only names the repair.
		if step, ok := GateTimeoutStep(a, s.Posture.HookTimeout); ok {
			r.Steps = append(r.Steps, step)
		}
		if step, ok := knownOffStep(a, "the commit review hook"); ok {
			r.Steps = append(r.Steps, step)
			open = true
		} else if _, ok := TrustStep(a.Harness, a.Trust, ""); ok {
			note := fmt.Sprintf("%s %s scope: %s; current hook trust cannot be verified", HarnessLabel(a.Harness), a.Scope, TrustPhrase(a.Harness, a.Trust))
			if phrase := ObservedPhrase(a); phrase != "" {
				note += " · " + phrase
			}
			r.Unverified = append(r.Unverified, note)
			if !open {
				unknownTrust = true
				// A review is recorded per harness, not per scope, so the harness is named
				// once beside an enforcing channel and never counted as one: the trust its
				// review ran under may since have lapsed.
				if a.Observed > 0 && a.ObservedCorpus == ledgerCorpus && !namedObserved[a.Harness] {
					namedObserved[a.Harness] = true
					observedUnverified = append(observedUnverified, fmt.Sprintf("%s (%s, hook trust unverified)",
						HarnessLabel(a.Harness), ObservedPhrase(a)))
				}
			}
			open = true
		}
		if open {
			continue
		}
		name := fmt.Sprintf("%s %s", HarnessLabel(a.Harness), a.Scope)
		if harness.ID(a.Harness) == harness.Pi {
			name += " " + PiLoadedSessions(a.Scope)
		}
		enforcing = append(enforcing, name)
	}
	if registered {
		steps, unverified := resolverSteps(s.Posture)
		r.Steps = append(r.Steps, steps...)
		r.Unverified = append(r.Unverified, unverified...)
		r.Unverified = append(r.Unverified, modLines(s.Posture)...)
	}
	if !registered {
		r.Steps = append([]Step{{
			Title: "no commit gate is registered, so nothing reviews a commit here",
			Fix:   "/steer-setup in a Claude Code or Codex session, or /skill:steer-setup in Pi",
		}}, r.Steps...)
	}
	r.Reviewing = len(enforcing) > 0 && !reviewerMissing
	switch {
	case r.Reviewing:
		r.Headline = "Commits here are reviewed before they land — " +
			strings.Join(append(enforcing, observedUnverified...), ", ") + "."
		r.StepsLead = "Setup problems:"
	case unknownTrust && len(r.Steps) == 0:
		r.Headline = "Commit review is configured; current hook trust cannot be verified by Steer."
		r.StepsLead = "Setup problems:"
	case registered:
		r.Headline = "Commit review has setup problems; no working channel is confirmed."
		r.StepsLead = "Setup problems:"
	default:
		r.Headline = "Commits here are NOT reviewed."
		r.StepsLead = "Before the first review:"
	}
	if r.Reviewing && !observed {
		r.Note = "no review observed yet — that is expected until the first commit in scope"
	}
	return r
}

// resolverSteps reports the resolver that reads review outcomes back. It never withholds
// the reviewing answer: a commit is still reviewed, but no result can count the review.
// Any working resolver reads every harness's ledger, so a missing one is a step only when
// no registration here resolves. A resolver whose trust is unconfirmed is a diagnostic,
// as the gate's own is: it may run, so it is no claim that none does.
func resolverSteps(p Posture) (steps []Step, unverified []string) {
	candidate := false
	for _, a := range p.Resolver {
		if !a.Registered {
			continue
		}
		if step, ok := CommandStep(a.Resolvable); ok {
			step.Title = "the review-outcome reader's command does not resolve here, so no review outcome is read"
			steps = append(steps, prefixHarness(step, a))
			continue
		}
		candidate = true
		if step, ok := knownOffStep(a, "the review-outcome reader"); ok {
			steps = append(steps, step)
		} else if _, ok := TrustStep(a.Harness, a.Trust, ""); ok {
			unverified = append(unverified, fmt.Sprintf("%s %s scope: review-outcome reader: %s; current hook trust cannot be verified",
				HarnessLabel(a.Harness), a.Scope, TrustPhrase(a.Harness, a.Trust)))
		}
	}
	if candidate || len(steps) > 0 {
		return steps, unverified
	}
	for _, g := range p.CommitGate {
		// A harness whose transcripts Steer cannot read has no reader to register.
		if entry, ok := harness.Get(harness.ID(g.Harness)); g.Registered && ok && entry.Capabilities.Transcripts {
			return []Step{{
				Title: "no review-outcome reader is registered beside the commit gate here, so review outcomes are read only when one runs elsewhere",
				Fix:   fmt.Sprintf("steer commit-gate install --harness %s --scope %s", g.Harness, g.Scope),
			}}, nil
		}
	}
	return nil, nil
}

// modLines reports the Claude Code mods that can run before a Claude Code
// registration. A mod's tool.call handler runs ahead of every settings-file
// PreToolUse hook and can answer a call so the gate never sees it, and its
// tool.check handler can approve a call the gate blocked. An uninspected mod is
// reported too: its handlers are unknown, not absent.
func modLines(p Posture) []string {
	claudeRegistered := false
	for _, a := range p.CommitGate {
		if a.Registered && a.Harness == string(harness.ClaudeCode) {
			claudeRegistered = true
		}
	}
	if !claudeRegistered {
		return nil
	}
	var out []string
	for _, m := range p.Mods {
		switch m.State {
		case mods.StateToolHooks:
			out = append(out, fmt.Sprintf("Claude Code mod %s handles %s, so it can skip or override Steer's hooks",
				m.ID, strings.Join(m.Handlers, ", ")))
		case mods.StateUninspected, mods.StateStale, mods.StateFailed:
			out = append(out, fmt.Sprintf("Claude Code mod %s is %s, so whether it can skip Steer's hooks is unknown — run steer mods inspect",
				m.ID, modStatePhrase(m.State)))
		}
	}
	return out
}

func modStatePhrase(state string) string {
	switch state {
	case mods.StateStale:
		return "changed since its inspection"
	case mods.StateFailed:
		return "not readable by Claude Code's validator"
	}
	return "not inspected"
}

// prefixHarness names the registration a step belongs to. One store serves several
// harnesses, so a bare step reads as the whole gate being broken.
func prefixHarness(step Step, a ScopeArming) Step {
	step.Title = fmt.Sprintf("%s %s scope: %s", HarnessLabel(a.Harness), a.Scope, step.Title)
	return step
}
