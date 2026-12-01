package cmd

import (
	"github.com/steer-sh/steer-cli/internal/builtinguard"
	"github.com/steer-sh/steer-cli/internal/builtinsetting"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/config"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/protection"
	"github.com/steer-sh/steer-cli/internal/status"
)

// globalProtectionRuns reports whether the global self-protection guard runs in
// every harness Steer is set up in; a read that fails reads as not running.
func globalProtectionRuns() bool {
	return status.ReadProtection().State == status.ProtectionOn
}

// globallyCovered reports whether every harness in targets is one the global
// guard runs in, so a project copy's removal leaves none of them unprotected.
func globallyCovered(targets []harness.Registrar) bool {
	setUp, err := builtinsetting.Targets()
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
	targets, err := builtinsetting.Targets()
	if err != nil {
		r.action("Self-protection was not checked: " + err.Error())
		return
	}
	for _, b := range builtinsetting.Settings {
		change, err := b.Apply(cfg, targets, builtinguard.Options{Unverified: verifyLater != nil})
		if err != nil {
			r.action("Steer's " + b.Guard.Label + " was not installed: " + err.Error())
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
func reportBuiltinChange(r *installReport, b builtinsetting.Setting, change builtinguard.Change, targets []harness.Registrar) {
	line := b.ChangeLine(change, harnessNames(targets))
	if line == "" {
		return
	}
	r.success(line)
	if change == builtinguard.Removed {
		return
	}
	for _, line := range []string{codexApprovalLine(claude.GlobalScope, targets), piReloadLine(claude.GlobalScope, targets)} {
		if line != "" {
			r.action(line)
		}
	}
}
