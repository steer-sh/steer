package status

import (
	"github.com/steer-sh/steer-cli/internal/beforepr"
	"github.com/steer-sh/steer-cli/internal/builtinguard"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/codex"
	"github.com/steer-sh/steer-cli/internal/config"
	"github.com/steer-sh/steer-cli/internal/guardscope"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/protection"
	"github.com/steer-sh/steer-cli/internal/settings"
)

// Self-protection states, as ProtectionReading.State spells them.
const (
	// ProtectionOn: the setting is on, a harness holds a global Steer registration,
	// the global store holds the current guard, and every such harness runs it.
	ProtectionOn = "on"
	// ProtectionOff: the setting turns it off.
	ProtectionOff = "off"
	// ProtectionMissing: Steer is set up in a harness, the setting is on, and the
	// global store holds no guard of Steer's under the id.
	ProtectionMissing = "missing"
	// ProtectionOutdated: the store holds an earlier revision of the guard.
	ProtectionOutdated = "outdated"
	// ProtectionNotRunning: the store holds the current guard, and a harness Steer
	// is set up in does not run it: no global master registration, a master that
	// does not carry the guard, a Codex runner awaiting approval, or a Pi guard
	// extension no Pi session has loaded.
	ProtectionNotRunning = "not-running"
	// ProtectionNotSetUp: no harness holds a global Steer registration, so no guard
	// is expected and a guard the store holds runs nowhere.
	ProtectionNotSetUp = "not-set-up"
	// ProtectionUnknown: the setting or the store could not be read.
	ProtectionUnknown = "unknown"
)

// ProtectionRepair is the command that installs or updates the guard.
const ProtectionRepair = "steer bin install"

// ProtectionReading is whether a guard Steer ships, self-protection or the
// before-PR review gate, stands where its setting says it should.
type ProtectionReading struct {
	State string `json:"state"`
	// Setting is "on" or "off", the value in force.
	Setting string `json:"setting"`
	// Store is protection.StoreState of the global store, or "unknown".
	Store string `json:"store"`
	// Legacy lists the scopes still holding the self-protection guard an earlier
	// Steer installed from its preset catalog.
	Legacy []string `json:"legacy"`
	// Reason says why a not-running guard does not run.
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
	// SetUp is whether a harness holds a global Steer registration, so a
	// reconcile can reach the store.
	SetUp bool `json:"-"`
}

// ReadProtection reads the setting, the global store and the harnesses Steer is
// set up in.
func ReadProtection() ProtectionReading {
	r, loaded := readBuiltin(protection.Guard, protection.Enabled)
	if !loaded {
		return r
	}
	for _, scope := range []string{claude.GlobalScope, claude.ProjectScope} {
		if legacy, err := protection.LegacyIn(scope); err == nil && legacy {
			r.Legacy = append(r.Legacy, scope)
		}
	}
	return r
}

// ReadBeforePR reads the before-PR review gate's setting against the global store
// and the harnesses Steer is set up in, in the states self-protection reads in.
func ReadBeforePR() ProtectionReading {
	r, _ := readBuiltin(beforepr.Guard, settings.BeforePROn)
	return r
}

// readBuiltin reads one built-in guard's setting, its global store state and
// whether every harness Steer is set up in runs it. loaded reports that the
// settings file was read.
func readBuiltin(g builtinguard.Guard, on func(config.Config) bool) (r ProtectionReading, loaded bool) {
	r = ProtectionReading{Setting: settingWord(on(config.Config{})), Store: ProtectionUnknown, Legacy: []string{}}
	cfg, err := config.Load()
	if err != nil {
		r.State, r.Error = ProtectionUnknown, err.Error()
		return r, false
	}
	enabled := on(cfg)
	r.Setting = settingWord(enabled)
	store, err := g.StoreState(claude.GlobalScope)
	if err != nil {
		r.State, r.Error = ProtectionUnknown, err.Error()
		return r, true
	}
	r.Store = store
	candidates, err := guardscope.HookRegistrars(true)
	if err != nil {
		r.State, r.Error = ProtectionUnknown, err.Error()
		return r, true
	}
	targets := SetUpTargets(candidates)
	r.SetUp = len(targets) > 0
	if store == protection.StoreCurrent {
		reason, err := notRunningReason(targets)
		if err != nil {
			r.State, r.Error = ProtectionUnknown, err.Error()
			return r, true
		}
		r.Reason = reason
	}
	r.State = protectionState(enabled, len(targets) > 0, r.Reason == "", store)
	if r.State != ProtectionNotRunning {
		r.Reason = ""
	}
	return r, true
}

func settingWord(on bool) string {
	if on {
		return protection.SettingOn
	}
	return protection.SettingOff
}

// GuardLine says, in one sentence, whether a built-in guard stands where its
// setting puts it, and the repair when it does not.
func GuardLine(r ProtectionReading) string {
	switch r.State {
	case ProtectionOn:
		return "Installed; every agent Steer is set up in runs it."
	case ProtectionOff:
		if r.Store == protection.StoreCurrent || r.Store == protection.StoreOutdated {
			return "Off, but the guard is still installed. Repair: " + ProtectionRepair
		}
		return "Not installed, as the setting is off."
	case ProtectionNotSetUp:
		return "Not running: no agent has Steer set up yet."
	case ProtectionMissing:
		if r.Store == protection.StoreForeign {
			return "On but not installed: a guard Steer did not install holds its name."
		}
		return "On but not installed. Repair: " + ProtectionRepair
	case ProtectionOutdated:
		return "Installed but out of date. Repair: " + ProtectionRepair
	case ProtectionNotRunning:
		return "Installed, but an agent does not run it: " + r.Reason + ". Repair: " + notRunningFix(r.Reason)
	}
	if r.Error != "" {
		return "Steer could not read it: " + r.Error
	}
	return "Steer could not read it."
}

// The reasons a current guard does not run.
const (
	reasonUnregistered = " does not register the global guard runner"
	reasonUncovered    = "the global guard runner does not carry the current guard"
	reasonUnapproved   = "Codex has not approved the global guard runner"
	reasonUnreadable   = "Steer could not read whether Codex approved the global guard runner"
	reasonPiUnloaded   = "no Pi session has loaded the global guard extension"
)

// notRunningReason names why the global master does not run the current guard
// in one of targets, or "" when every target runs it.
func notRunningReason(targets []harness.Registrar) (string, error) {
	for _, target := range targets {
		registered, err := target.MasterRegistered(claude.GlobalScope)
		if err != nil {
			return "", err
		}
		if !registered {
			return target.Harness().DisplayName + reasonUnregistered, nil
		}
	}
	if len(targets) > 0 && claude.MasterCovers(claude.GlobalScope) != nil {
		return reasonUncovered, nil
	}
	for _, target := range targets {
		switch target.Harness().ID {
		case harness.Codex:
			a := codex.MasterArming(claude.GlobalScope, ".")
			switch {
			case a.Registered && !a.TrustStateKnown:
				return reasonUnreadable, nil
			case a.Registered && !a.TrustRecordPresent:
				return reasonUnapproved, nil
			}
		case harness.Pi:
			// An extension an older Steer wrote still enforces, so an unknown load
			// counts as running.
			if runnerTrust(harness.Pi, claude.GlobalScope) == TrustMissing {
				return reasonPiUnloaded, nil
			}
		}
	}
	return "", nil
}

func protectionState(enabled, setUp, running bool, store string) string {
	switch {
	case !enabled:
		return ProtectionOff
	case !setUp:
		// A guard no harness runs protects nothing, as after steer uninstall.
		return ProtectionNotSetUp
	case store == protection.StoreCurrent && !running:
		return ProtectionNotRunning
	case store == protection.StoreCurrent:
		return ProtectionOn
	case store == protection.StoreOutdated:
		return ProtectionOutdated
	}
	return ProtectionMissing
}

// notRunningFix is the step that makes an agent run a guard it does not, for
// the reason the reading gave.
func notRunningFix(reason string) string {
	switch reason {
	case reasonUnapproved:
		return "Open /hooks in Codex and approve Steer's hooks."
	case reasonUnreadable:
		return "Inspect /hooks in Codex."
	case reasonPiUnloaded:
		return "Run /reload in each running Pi session, or start Pi again."
	}
	return ProtectionRepair
}

// Names of the built-in guards as the health issues spell them.
const (
	protectionName = "self-protection"
	beforePRName   = "the before-PR review gate"
)

// protectionIssues reports self-protection's builtinIssues, the setting turning it
// off, and an earlier Steer's copy a scope still holds.
func protectionIssues(p ProtectionReading, folded bool) []Issue {
	out := builtinIssues(protectionName, protection.HookName, p, folded)
	if p.State == ProtectionOff {
		out = append([]Issue{{Severity: SeverityInfo, Title: "Self-protection is off",
			Detail: []string{"An agent can change Steer's own hooks, settings and registrations."},
			Fix:    "steer config set " + protection.SettingKey + " on"}}, out...)
	}
	for _, scope := range p.Legacy {
		// The rebuild retires a repository's copy only while the global guard runs.
		if scope != claude.ProjectScope || p.State != ProtectionOn {
			continue
		}
		out = append(out, Issue{Severity: SeverityInfo,
			Title:  "This repository carries the self-protection guard an earlier Steer installed",
			Detail: []string{"The global guard now protects every repository; this copy runs the old rules."},
			Fix:    "steer hooks rebuild --scope project"})
	}
	return out
}

// builtinIssues reports a built-in guard, named name and stored under id, that its
// setting expects and the store lacks or holds out of date, that an agent does not
// run, that Steer could not read, or that the store still holds with the setting
// off while a harness is set up. Off with no guard, and no harness set up, read as
// no issue. An outdated
// guard staleIssues folded into its own issue is not repeated.
func builtinIssues(name, id string, p ProtectionReading, folded bool) []Issue {
	title := capitalize(name)
	switch p.State {
	case ProtectionMissing:
		if p.Store == protection.StoreForeign {
			// bin install refuses to replace what it did not install.
			return []Issue{{Severity: SeverityAttention, Title: title + " is on but not installed",
				Detail: []string{"A guard or file Steer did not install holds the id " + id + "."}}}
		}
		return []Issue{{Severity: SeverityAttention, Title: title + " is on but not installed",
			Detail: []string{}, Fix: ProtectionRepair}}
	case ProtectionOutdated:
		if folded {
			return nil
		}
		return []Issue{{Severity: SeverityAttention, Title: title + " is out of date", Fix: ProtectionRepair}}
	case ProtectionNotRunning:
		return []Issue{{Severity: SeverityAttention, Title: title + " is installed but an agent does not run it",
			Detail: []string{p.Reason}, Fix: notRunningFix(p.Reason)}}
	case ProtectionUnknown:
		return []Issue{{Severity: SeverityUnchecked, Title: "Steer could not check " + name,
			Detail: []string{p.Error}}}
	case ProtectionOff:
		// With no harness set up, bin install reaches no store and the guard runs nowhere.
		if p.SetUp && (p.Store == protection.StoreCurrent || p.Store == protection.StoreOutdated) {
			return []Issue{{Severity: SeverityAttention, Title: title + " is off but still installed",
				Fix: ProtectionRepair}}
		}
	}
	return nil
}
