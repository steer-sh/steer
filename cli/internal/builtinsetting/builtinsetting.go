// Package builtinsetting ties each guard Steer ships to the setting that turns it
// on or off, and applies a setting to the harnesses Steer is set up in. `steer
// config set`, `steer bin install`, a global hooks rebuild and the dashboard all
// change a built-in guard through Apply or Written.
package builtinsetting

import (
	"fmt"

	"github.com/steer-sh/steer-cli/internal/beforepr"
	"github.com/steer-sh/steer-cli/internal/builtinguard"
	"github.com/steer-sh/steer-cli/internal/config"
	"github.com/steer-sh/steer-cli/internal/guardscope"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/protection"
	"github.com/steer-sh/steer-cli/internal/settings"
	"github.com/steer-sh/steer-cli/internal/status"
)

// Setting is a guard Steer ships and installs in the global store while its
// setting is on.
type Setting struct {
	Guard builtinguard.Guard
	// Key is the steer config key that turns the guard on or off.
	Key     string
	Enabled func(config.Config) bool
	// Does says what the installed guard does, as one clause after "it".
	Does string
}

// Settings are the guards Steer ships, in the order an install reconciles them.
var Settings = []Setting{
	{Guard: protection.Guard, Key: protection.SettingKey, Enabled: protection.Enabled,
		Does: "blocks an agent from changing Steer's own hooks, settings and registrations"},
	{Guard: beforepr.Guard, Key: settings.BeforePRKey, Enabled: settings.BeforePROn,
		Does: "holds an agent's gh pr create until a branch review covers HEAD"},
}

// For returns the built-in guard a settings key turns on or off.
func For(key string) (Setting, bool) {
	for _, s := range Settings {
		if s.Key == key {
			return s, true
		}
	}
	return Setting{}, false
}

// Targets are the harnesses Steer is set up in, which are the only ones a built-in
// guard registers into: Steer never sets up a harness on its own.
func Targets() ([]harness.Registrar, error) {
	candidates, err := guardscope.HookRegistrars(true)
	if err != nil {
		return nil, err
	}
	return status.SetUpTargets(candidates), nil
}

// Apply installs, updates or removes the guard to match cfg in targets, and
// returns what it changed.
func (s Setting) Apply(cfg config.Config, targets []harness.Registrar, opts builtinguard.Options) (builtinguard.Change, error) {
	return s.Guard.Reconcile(s.Enabled(cfg), targets, opts)
}

// Outcome is what writing a setting did to its guard.
type Outcome struct {
	Change  builtinguard.Change
	Targets []harness.Registrar
	// Err is why the guard was not changed.
	Err error
	// Waiting reports that the setting is on and no agent has Steer set up, so
	// nothing was installed.
	Waiting bool
}

// Written applies cfg, a settings value just written, to the guard in the
// harnesses Steer is set up in.
func (s Setting) Written(cfg config.Config) Outcome {
	targets, err := Targets()
	if err != nil {
		return Outcome{Err: fmt.Errorf("%w; steer bin install applies the setting", err)}
	}
	if len(targets) == 0 {
		return Outcome{Waiting: s.Enabled(cfg)}
	}
	change, err := s.Apply(cfg, targets, builtinguard.Options{})
	return Outcome{Change: change, Targets: targets, Err: err}
}

// Line is the sentence that names what a write did, or "" when it changed nothing.
func (s Setting) Line(o Outcome) string {
	switch {
	case o.Err != nil:
		return "The guard was not changed: " + o.Err.Error()
	case o.Waiting:
		return "No agent has Steer set up yet; Steer's " + s.Guard.Label +
			" is installed once one does (steer bin install)."
	}
	return s.ChangeLine(o.Change, harness.DisplayNames(o.Targets))
}

// ChangeLine is the sentence that names what Apply did in the harnesses named,
// or "" when it changed nothing.
func (s Setting) ChangeLine(change builtinguard.Change, names string) string {
	switch change {
	case builtinguard.Installed:
		return "Installed Steer's " + s.Guard.Label + " for " + names +
			"; it " + s.Does + ". " + s.Guard.OffCommand + " turns it off."
	case builtinguard.Updated:
		return "Updated Steer's " + s.Guard.Label + " guard."
	case builtinguard.Removed:
		return "Removed Steer's " + s.Guard.Label + " guard, as its setting is off."
	}
	return ""
}
