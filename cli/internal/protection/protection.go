// Package protection owns Steer's self-protection: a guard Steer installs in the
// global store, whenever the setting allows it, that blocks an agent from editing
// Steer's own state, settings and hook registrations to get past a block.
//
// It is best-effort and lexical. It stops a careless agent; an agent that hides a
// write behind bash -c, an interpreter, eval or a variable gets past it.
package protection

import (
	_ "embed"
	"strings"

	"github.com/steer-sh/steer-cli/internal/builtinguard"
	"github.com/steer-sh/steer-cli/internal/builtinguard/policy"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/config"
	"github.com/steer-sh/steer-cli/internal/harness"
)

//go:embed guard.py
var guardSource []byte

const (
	// HookName is the guard's id in the global store. An earlier Steer installed
	// the same id from its preset catalog, in either scope.
	HookName = "steer-self-protection"
	// SettingKey is the steer config key that turns the guard off.
	SettingKey = "protection.self"
	// Rule is the line the guard adds to each harness's Steer Rules section.
	Rule = "never change Steer's own hooks, settings or harness registrations, or turn its protection off | tell the user what was blocked and let them change Steer"
	// HookVersion labels the guard's revision in the manifest.
	HookVersion = "self-protection-v1"
	// OffCommand is the command the user runs to turn the guard off.
	OffCommand = "steer config set " + SettingKey + " off"
)

// Setting values. An empty value is the default, which is on.
const (
	SettingOn  = "on"
	SettingOff = "off"
)

// Enabled reports whether the settings file leaves self-protection on.
func Enabled(cfg config.Config) bool {
	return strings.TrimSpace(cfg.Protection.Self) != SettingOff
}

// Guard is the self-protection guard's lifecycle in the global store.
var Guard = builtinguard.Guard{
	Policy:      policy.SelfProtection,
	Rule:        Rule,
	HookVersion: HookVersion,
	Content:     builtinguard.WithShellHelpers(guardSource),
	OffReason:   "self-protection was turned off",
	Legacy:      Legacy,
}

// Desired is the guard this binary installs.
func Desired() claude.DesiredHook { return Guard.Desired() }

// Installed states of the global store's self-protection guard; see builtinguard.
const (
	StoreAbsent   = builtinguard.StoreAbsent
	StoreCurrent  = builtinguard.StoreCurrent
	StoreOutdated = builtinguard.StoreOutdated
	StoreForeign  = builtinguard.StoreForeign
)

// StoreState reads the scope's self-protection guard against Desired.
func StoreState(scope string) (string, error) { return Guard.StoreState(scope) }

// Legacy reports whether entry is the self-protection guard an earlier Steer
// installed from its preset catalog.
func Legacy(entry claude.ManifestEntry) bool {
	return strings.EqualFold(strings.TrimSpace(entry.Source), claude.SourceFactory) &&
		strings.TrimSpace(entry.SourceID) == HookName
}

// LegacyIn reports whether the scope's store holds that earlier guard.
func LegacyIn(scope string) (bool, error) { return Guard.LegacyIn(scope) }

// Change is what Reconcile did to the global store.
type Change = builtinguard.Change

const (
	Unchanged = builtinguard.Unchanged
	Installed = builtinguard.Installed
	Updated   = builtinguard.Updated
	Removed   = builtinguard.Removed
)

// Options controls one Reconcile.
type Options = builtinguard.Options

// Reconcile brings the global store in line with the setting; see
// builtinguard.Guard.Reconcile.
func Reconcile(enabled bool, targets []harness.Registrar, opts Options) (Change, error) {
	return Guard.Reconcile(enabled, targets, opts)
}

// RetireLegacy archives and removes the self-protection guard an earlier Steer
// installed in scope from its catalog, which the caller does only while the global
// guard runs in its place. It reports whether it removed one.
func RetireLegacy(scope string, targets ...harness.Registrar) (bool, error) {
	legacy, err := LegacyIn(scope)
	if err != nil || !legacy {
		return false, err
	}
	opts := claude.RemoveOptions{Reason: "self-protection now runs from the global store"}
	if _, err := claude.RemoveManagedHook(scope, HookName, opts, targets...); err != nil {
		return false, err
	}
	return true, nil
}
