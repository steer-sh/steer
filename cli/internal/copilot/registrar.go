// Package copilot adapts Copilot CLI to the guard lifecycle. Copilot CLI runs a
// repository's .claude/settings.json hooks and reads its CLAUDE.md, so project
// scope is Claude Code's registration; global scope is a hook file Steer owns
// whole under the Copilot home, and rules in its copilot-instructions.md.
package copilot

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/steer-sh/steer-cli/internal/atomicfile"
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

// GuardsPath names the global hook file holding the master registration.
func GuardsPath() (string, error) {
	dir, err := globalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "hooks", GuardsFileName), nil
}

// MasterCommand is the global hook command that runs the master.
func MasterCommand() (string, error) {
	master, err := hookstore.MasterRegistration(harness.GlobalScope, "")
	if err != nil {
		return "", err
	}
	return guard.Invocation(master, string(harness.Copilot))
}

type commandHook struct {
	Type    string `json:"type"`
	Bash    string `json:"bash"`
	Matcher string `json:"matcher,omitempty"`
}

type hookFile struct {
	Version int                      `json:"version"`
	Hooks   map[string][]commandHook `json:"hooks"`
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

// registeredCommand reads the master command out of the global hook file, or ""
// when the file is absent or names no master.
func registeredCommand() (string, error) {
	path, err := GuardsPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var file hookFile
	if err := json.Unmarshal(data, &file); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	for _, hook := range file.Hooks["PreToolUse"] {
		if runsMaster(hook.Bash) {
			return hook.Bash, nil
		}
	}
	return "", nil
}

// soleMaster reports whether the global hook file holds only the one hook Steer
// writes, so Steer may replace or delete it without losing a hook of the user's.
func soleMaster() (bool, error) {
	path, err := GuardsPath()
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return false, nil
	}
	for key := range top {
		if key != "version" && key != "hooks" {
			return false, nil
		}
	}
	// The typed decode refuses a value of another type; the raw one, a key Steer
	// does not write.
	var typed hookFile
	if err := json.Unmarshal(data, &typed); err != nil {
		return false, nil
	}
	var raw struct {
		Hooks map[string][]map[string]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return false, nil
	}
	hooks := raw.Hooks["PreToolUse"]
	if len(raw.Hooks) != 1 || len(hooks) != 1 {
		return false, nil
	}
	for key := range hooks[0] {
		if key != "type" && key != "bash" && key != "matcher" {
			return false, nil
		}
	}
	var command string
	if err := json.Unmarshal(hooks[0]["bash"], &command); err != nil {
		return false, nil
	}
	return ownCommand(command), nil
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

// refuseUnowned fails when the global hook file exists and holds anything but
// the one hook Steer writes, so a file or hook of the user's is never replaced
// or deleted.
func refuseUnowned() error {
	path, err := GuardsPath()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	sole, err := soleMaster()
	if err != nil {
		return err
	}
	if !sole {
		return fmt.Errorf("%s holds hooks Steer did not write; move them to another file in that directory and retry", path)
	}
	return nil
}

// hookFileContent is the global hook file RegisterMaster writes.
func hookFileContent(command string) ([]byte, error) {
	data, err := json.MarshalIndent(hookFile{Version: 1, Hooks: map[string][]commandHook{
		"PreToolUse": {{Type: "command", Bash: command, Matcher: MasterMatcher}},
	}}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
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
	if err := refuseUnowned(); err != nil {
		return err
	}
	command, err := MasterCommand()
	if err != nil {
		return err
	}
	path, err := GuardsPath()
	if err != nil {
		return err
	}
	data, err := hookFileContent(command)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return atomicfile.WriteFile(path, data, 0o644)
}

// RemoveMaster deletes the global hook file Steer owns.
func (Registrar) RemoveMaster(scope string) error {
	if isProject(scope) {
		return claude.Registrar{}.RemoveMaster(scope)
	}
	if err := refuseUnowned(); err != nil {
		return err
	}
	path, err := GuardsPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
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
	return registeredCommand()
}

// MasterCommandStale reports a registered hook file that differs from the one
// RegisterMaster writes, in its command, matcher or any other field.
func (r Registrar) MasterCommandStale(scope string) (bool, error) {
	if isProject(scope) {
		return claude.Registrar{}.MasterCommandStale(scope)
	}
	command, err := registeredCommand()
	if err != nil || command == "" {
		return false, err
	}
	// A file holding a hook of the user's is never rewritten.
	if sole, err := soleMaster(); err != nil || !sole {
		return false, err
	}
	want, err := MasterCommand()
	if err != nil {
		return false, err
	}
	content, err := hookFileContent(want)
	if err != nil {
		return false, err
	}
	path, err := GuardsPath()
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	return string(data) != string(content), nil
}

var _ harness.Registrar = Registrar{}
