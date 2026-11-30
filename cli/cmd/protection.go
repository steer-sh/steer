package cmd

import (
	"github.com/steer-sh/steer-cli/internal/beforepr"
	"github.com/steer-sh/steer-cli/internal/builtinguard"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/config"
	"github.com/steer-sh/steer-cli/internal/guardscope"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/protection"
	"github.com/steer-sh/steer-cli/internal/settings"
	"github.com/steer-sh/steer-cli/internal/status"
)

// protectionTargets are the harnesses Steer is set up in, which are the only ones
// self-protection registers into: Steer never sets up a harness on its own.
func protectionTargets() ([]harness.Registrar, error) {
	candidates, err := guardscope.HookRegistrars(true)
	if err != nil {
		return nil, err
	}
	return status.SetUpTargets(candidates), nil
}

// globalProtectionRuns reports whether the global self-protection guard runs in
// every harness Steer is set up in; a read that fails reads as not running.
func globalProtectionRuns() bool {
	return status.ReadProtection().State == status.ProtectionOn
}

// globallyCovered reports whether every harness in targets is one the global
// guard runs in, so a project copy's removal leaves none of them unprotected.
func globallyCovered(targets []harness.Registrar) bool {
	setUp, err := protectionTargets()
	if err != nil {
		return false
	}
	for _, target := range targets {
		covered := false
		for _, s := range setUp {
			covered = covered || s.Harness().ID == target.Harness().ID
		}
		if !covered {
			return false
		}
	}
	return true
}

// builtinSetting is a guard Steer ships and installs in the global store while
// its setting is on.
type builtinSetting struct {
	guard builtinguard.Guard
	// key is the steer config key that turns the guard on or off.
	key     string
	enabled func(config.Config) bool
	// does says what the installed guard does, as one clause after "it".
	does string
}

// builtinSettings are the guards Steer ships, in the order an install reconciles them.
var builtinSettings = []builtinSetting{
	{guard: protection.Guard, key: protection.SettingKey, enabled: protection.Enabled,
		does: "blocks an agent from changing Steer's own hooks, settings and registrations"},
	{guard: beforepr.Guard, key: "branch_reviewer.before_pr", enabled: settings.BeforePROn,
		does: "holds an agent's gh pr create until a branch review covers HEAD"},
}

// builtinFor returns the built-in guard a settings key turns on or off.
func builtinFor(key string) (builtinSetting, bool) {
	for _, b := range builtinSettings {
		if b.key == key {
			return b, true
		}
	}
	return builtinSetting{}, false
}

// reconcileBuiltins brings each built-in guard in line with its setting and
// reports each change through r. A failure is a step left to the operator, never a
// failed install: the rest of the install still stands. With verifyLater set, the
// fixture rerun after a change runs off this process.
func reconcileBuiltins(r *installReport, verifyLater func(scope string)) {
	cfg, err := config.Load()
	if err != nil {
		r.action("Steer could not read its settings, so self-protection was not checked: " + err.Error())
		return
	}
	targets, err := protectionTargets()
	if err != nil {
		r.action("Self-protection was not checked: " + err.Error())
		return
	}
	for _, b := range builtinSettings {
		change, err := b.guard.Reconcile(b.enabled(cfg), targets,
			builtinguard.Options{Unverified: verifyLater != nil})
		if err != nil {
			r.action("Steer's " + b.guard.Label + " was not installed: " + err.Error())
			continue
		}
		if change != builtinguard.Unchanged && verifyLater != nil {
			verifyLater(claude.GlobalScope)
		}
		reportBuiltinChange(r, b, change, targets)
	}
	if legacy, err := protection.LegacyIn(claude.ProjectScope); err == nil && legacy && globalProtectionRuns() {
		r.action("This repository carries the self-protection guard an earlier Steer installed; " +
			"the global guard now protects it. Run: steer hooks rebuild --scope project")
	}
}

// reportBuiltinChange names what a reconcile of one built-in guard did, and the
// approval Codex or the /reload Pi needs before it runs the guard runner.
func reportBuiltinChange(r *installReport, b builtinSetting, change builtinguard.Change, targets []harness.Registrar) {
	switch change {
	case builtinguard.Installed:
		r.success("Installed Steer's " + b.guard.Label + " for " + harnessNames(targets) +
			"; it " + b.does + ". " + b.guard.OffCommand + " turns it off.")
	case builtinguard.Updated:
		r.success("Updated Steer's " + b.guard.Label + " guard.")
	case builtinguard.Removed:
		r.success("Removed Steer's " + b.guard.Label + " guard, as its setting is off.")
		return
	default:
		return
	}
	for _, line := range []string{codexApprovalLine(claude.GlobalScope, targets), piReloadLine(claude.GlobalScope, targets)} {
		if line != "" {
			r.action(line)
		}
	}
}
