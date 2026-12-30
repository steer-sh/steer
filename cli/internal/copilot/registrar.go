// Package copilot adapts Copilot CLI to the guard lifecycle. Copilot CLI runs a
// repository's .claude/settings.json hooks and reads its CLAUDE.md, so project
// scope is Claude Code's registration; global scope is a hook file Steer owns
// whole under the Copilot home, and rules in its copilot-instructions.md.
package copilot

import (
	"path/filepath"
	"strings"

	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/guard"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/hookstore"
	"github.com/steer-sh/steer-cli/internal/instructions"
	"github.com/steer-sh/steer-cli/internal/shellword"
)

// GuardsFileName is the global hook file that registers the guard master.
const GuardsFileName = "steer-guards.json"

// MasterMatcher is a regular expression the whole tool name must match. Every
// tool reaches the master, which normalizes the shapes it knows.
const MasterMatcher = ".*"

func entry() harness.Harness {
	h, _ := harness.Get(harness.Copilot)
	return h
}

func isProject(scope string) bool {
	return strings.EqualFold(strings.TrimSpace(scope), harness.ProjectScope)
}

func globalDir() (string, error) { return entry().ConfigDir(harness.GlobalScope, "") }

// guardsFile is the global hook file that runs the guard master.
var guardsFile = ownedFile{name: GuardsFileName, event: preToolUse, matcher: MasterMatcher, runs: runsMaster, owns: ownCommand}

// GuardsPath names the global hook file holding the master registration.
func GuardsPath() (string, error) { return guardsFile.path() }

// MasterCommand is the global hook command that runs the master.
func MasterCommand() (string, error) {
	master, err := hookstore.MasterRegistration(harness.GlobalScope, "")
	if err != nil {
		return "", err
	}
	return guard.Invocation(master, string(harness.Copilot))
}

// runsMaster reports a command that runs the global store's master, at its
// neutral or legacy path, with python3, not one that only names a file of that
// name.
func runsMaster(command string) bool {
	program, _, ok := shellword.Split(command)
	if !ok || program != "python3" {
		return false
	}
	path := hookstore.MasterPathFromCommand(command)
	// Either store can be the one in use, and a hook written under the other
	// stays Steer's to repair or remove.
	for _, dir := range []func(string) (string, error){hookstore.Dir, hookstore.LegacyDir} {
		store, err := dir(harness.GlobalScope)
		if err == nil && path == filepath.ToSlash(filepath.Join(store, hookstore.MasterName)) {
			return true
		}
	}
	return false
}

// ownCommand reports a command Steer writes: the master in either store, run with
// python3, with or without the --harness argument, and nothing appended.
func ownCommand(command string) bool {
	for _, dir := range []func(string) (string, error){hookstore.Dir, hookstore.LegacyDir} {
		store, err := dir(harness.GlobalScope)
		if err != nil {
			continue
		}
		written, err := guard.Invocation(filepath.Join(store, hookstore.MasterName), string(harness.Copilot))
		if err == nil && (command == written || command == strings.TrimSuffix(written, " --harness copilot")) {
			return true
		}
	}
	return false
}

// Registrar adapts Copilot CLI to the guard lifecycle.
type Registrar struct{}

func (Registrar) Harness() harness.Harness { return entry() }

// RegisterMaster writes the global hook file whole. Project scope registers
// through Claude Code's settings.json, which Copilot CLI runs.
func (Registrar) RegisterMaster(scope string) error {
	if isProject(scope) {
		return claude.Registrar{}.RegisterMaster(scope)
	}
	command, err := MasterCommand()
	if err != nil {
		return err
	}
	_, err = guardsFile.write(command, 0)
	return err
}

// RemoveMaster deletes the global hook file Steer owns.
func (Registrar) RemoveMaster(scope string) error {
	if isProject(scope) {
		return claude.Registrar{}.RemoveMaster(scope)
	}
	_, _, err := guardsFile.remove()
	return err
}

func (r Registrar) SetRules(rules []string, scope string) error {
	if isProject(scope) {
		return claude.Registrar{}.SetRules(rules, scope)
	}
	path, err := r.InstructionPath(scope)
	if err != nil {
		return err
	}
	return instructions.SetScopedRules(path, rules, scope)
}

func (Registrar) InstructionPath(scope string) (string, error) {
	if isProject(scope) {
		return claude.Registrar{}.InstructionPath(scope)
	}
	dir, err := globalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, entry().InstructionFileFor(scope)), nil
}

func (r Registrar) MasterRegistered(scope string) (bool, error) {
	path, err := r.RegisteredMasterPath(scope)
	return path != "", err
}

func (r Registrar) RegisteredMasterPath(scope string) (string, error) {
	if isProject(scope) {
		return claude.Registrar{}.RegisteredMasterPath(scope)
	}
	command, err := r.RegisteredMasterCommand(scope)
	return hookstore.MasterPathFromCommand(command), err
}

// RegisteredMasterCommand reads back the command the hook file runs the master with.
func (Registrar) RegisteredMasterCommand(scope string) (string, error) {
	if isProject(scope) {
		return claude.Registrar{}.RegisteredMasterCommand(scope)
	}
	hook, _, _, err := guardsFile.registered()
	return hook.Bash, err
}

// MasterCommandStale reports a registered hook file that differs from the one
// RegisterMaster writes, in its command, matcher or any other field.
func (r Registrar) MasterCommandStale(scope string) (bool, error) {
	if isProject(scope) {
		return claude.Registrar{}.MasterCommandStale(scope)
	}
	want, err := MasterCommand()
	if err != nil {
		return false, err
	}
	return guardsFile.stale(want, 0)
}

var _ harness.Registrar = Registrar{}
