package copilot

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/steer-sh/steer-cli/internal/atomicfile"
)

// preToolUse and stop are Claude Code event names. Under them Copilot CLI sends
// Claude Code's payload and honours Claude Code's reply.
const (
	preToolUse = "PreToolUse"
	stop       = "Stop"
)

// DefaultHookTimeout is Copilot CLI's default hook timeout in seconds, which
// applies to a hook that carries no timeoutSec.
const DefaultHookTimeout = 30

// commandHook is a hook as Steer reads it back.
type commandHook struct {
	Type    string `json:"type"`
	Bash    string `json:"bash"`
	Matcher string `json:"matcher,omitempty"`
}

type hookFile struct {
	Version int                      `json:"version"`
	Hooks   map[string][]commandHook `json:"hooks"`
}

// writtenHook is a hook as Steer writes it: a timed one carries its wall clock.
type writtenHook struct {
	Type       string `json:"type"`
	Bash       string `json:"bash"`
	Matcher    string `json:"matcher,omitempty"`
	TimeoutSec int    `json:"timeoutSec,omitempty"`
}

type writtenFile struct {
	Version int                      `json:"version"`
	Hooks   map[string][]writtenHook `json:"hooks"`
}

// ownedFile is one global hook file Steer owns whole: a single hook on one event
// running a command Steer writes, and nothing else. Steer replaces, rewrites or
// deletes it only while it holds exactly that.
type ownedFile struct {
	// name is the file's name in Copilot CLI's global hooks directory.
	name string
	// event is the Claude Code event the hook answers.
	event string
	// matcher is the tool-name pattern the hook carries; "" writes none.
	matcher string
	// timed marks a hook that carries timeoutSec.
	timed bool
	// runs reports a command whose hook registers this file's channel.
	runs func(command string) bool
	// owns reports a command exactly as Steer writes it into this file.
	owns func(command string) bool
}

func (f ownedFile) path() (string, error) {
	dir, err := globalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "hooks", f.name), nil
}

// read returns the file's bytes, or nil when it is absent.
func (f ownedFile) read() ([]byte, string, error) {
	path, err := f.path()
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, path, nil
	}
	return data, path, err
}

// registered returns the hook that runs this file's channel and its timeoutSec,
// DefaultHookTimeout where it carries none, or ok false when the file is absent or names none.
func (f ownedFile) registered() (hook commandHook, timeout int, ok bool, err error) {
	data, path, err := f.read()
	if err != nil || data == nil {
		return commandHook{}, 0, false, err
	}
	var file hookFile
	if err := json.Unmarshal(data, &file); err != nil {
		return commandHook{}, 0, false, fmt.Errorf("%s: %w", path, err)
	}
	for i, h := range file.Hooks[f.event] {
		if f.runs(h.Bash) {
			// A missing timeout, or one of another type, reads as Copilot's default.
			timeout = DefaultHookTimeout
			var timed struct {
				Hooks map[string][]struct {
					TimeoutSec int `json:"timeoutSec"`
				} `json:"hooks"`
			}
			if json.Unmarshal(data, &timed) == nil && i < len(timed.Hooks[f.event]) &&
				timed.Hooks[f.event][i].TimeoutSec > 0 {
				timeout = timed.Hooks[f.event][i].TimeoutSec
			}
			return h, timeout, true, nil
		}
	}
	return commandHook{}, 0, false, nil
}

// sole reports whether the file holds only the one hook Steer writes, so Steer
// may replace or delete it without losing a hook of the user's.
func (f ownedFile) sole() (bool, error) {
	data, _, err := f.read()
	if err != nil {
		return false, err
	}
	if data == nil {
		return false, os.ErrNotExist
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
	var typed writtenFile
	if err := json.Unmarshal(data, &typed); err != nil {
		return false, nil
	}
	var raw struct {
		Hooks map[string][]map[string]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return false, nil
	}
	hooks := raw.Hooks[f.event]
	if len(raw.Hooks) != 1 || len(hooks) != 1 {
		return false, nil
	}
	for key := range hooks[0] {
		switch key {
		case "type", "bash":
		case "matcher":
			if f.matcher == "" {
				return false, nil
			}
		case "timeoutSec":
			if !f.timed {
				return false, nil
			}
		default:
			return false, nil
		}
	}
	var command string
	if err := json.Unmarshal(hooks[0]["bash"], &command); err != nil {
		return false, nil
	}
	return f.owns(command), nil
}

// refuseUnowned fails when the file exists and holds anything but the one hook
// Steer writes, so a file or hook of the user's is never replaced or deleted.
func (f ownedFile) refuseUnowned() error {
	path, err := f.path()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	sole, err := f.sole()
	if err != nil {
		return err
	}
	if !sole {
		return fmt.Errorf("%s holds hooks Steer did not write; move them to another file in that directory and retry", path)
	}
	return nil
}

// content is the file write produces for command. timeout is ignored unless the
// file is timed.
func (f ownedFile) content(command string, timeout int) ([]byte, error) {
	if !f.timed {
		timeout = 0
	}
	data, err := json.MarshalIndent(writtenFile{Version: 1, Hooks: map[string][]writtenHook{
		f.event: {{Type: "command", Bash: command, Matcher: f.matcher, TimeoutSec: timeout}},
	}}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// write replaces the file whole with the one hook running command, and returns
// its path.
func (f ownedFile) write(command string, timeout int) (string, error) {
	if !f.owns(command) {
		return "", fmt.Errorf("%q is not a command Steer writes into %s", command, f.name)
	}
	if err := f.refuseUnowned(); err != nil {
		return "", err
	}
	path, err := f.path()
	if err != nil {
		return "", err
	}
	data, err := f.content(command, timeout)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return path, atomicfile.WriteFile(path, data, 0o644)
}

// remove deletes the file Steer owns, and reports whether one was there.
func (f ownedFile) remove() (string, bool, error) {
	if err := f.refuseUnowned(); err != nil {
		return "", false, err
	}
	path, err := f.path()
	if err != nil {
		return "", false, err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, false, nil
	}
	return path, err == nil, err
}

// stale reports a registered file of Steer's own that differs from the one write
// produces for command, in its command, matcher or any other field.
func (f ownedFile) stale(command string, timeout int) (bool, error) {
	_, _, ok, err := f.registered()
	if err != nil || !ok {
		return false, err
	}
	// A file holding a hook of the user's is never rewritten.
	if sole, err := f.sole(); err != nil || !sole {
		return false, err
	}
	content, err := f.content(command, timeout)
	if err != nil {
		return false, err
	}
	data, _, err := f.read()
	if err != nil {
		return false, err
	}
	return string(data) != string(content), nil
}

// Arming is what a global hook file Steer owns says about its channel.
type Arming struct {
	// Registered is true when the file holds a hook running the channel.
	Registered bool
	// Matcher is the tool-name pattern the hook carries.
	Matcher string
	// Timeout is the hook's timeoutSec, or DefaultHookTimeout where it carries none.
	Timeout int
	// Command is the registered command verbatim.
	Command string
	// Path is the hook file.
	Path string
	// Owned is true when the file holds only the hook Steer writes, so Steer may
	// rewrite or delete it.
	Owned bool

	// matcher is the pattern Steer writes into the file.
	matcher string
}

// Effective reports whether the hook carries the matcher Steer writes, so it runs
// for the calls its channel answers.
func (a Arming) Effective() bool {
	return a.Registered && a.Matcher == a.matcher
}

// arming reads the file at scope. Project scope is Claude Code's registration, so
// it reads as no Copilot registration there; an unreadable file reads as none too.
func (f ownedFile) arming(scope string) Arming {
	if isProject(scope) {
		return Arming{}
	}
	path, _ := f.path()
	hook, timeout, ok, err := f.registered()
	if err != nil || !ok {
		return Arming{Path: path, matcher: f.matcher}
	}
	owned, _ := f.sole()
	return Arming{Registered: true, Matcher: hook.Matcher, Timeout: timeout, Command: hook.Bash,
		Path: path, Owned: owned, matcher: f.matcher}
}

// register writes the file at scope, refusing project scope with projectErr.
func (f ownedFile) register(scope, command string, timeout int, projectErr error) (string, error) {
	if isProject(scope) {
		return "", projectErr
	}
	return f.write(command, timeout)
}

// unregister deletes the file at scope, refusing project scope with projectErr.
func (f ownedFile) unregister(scope string, projectErr error) (string, bool, error) {
	if isProject(scope) {
		return "", false, projectErr
	}
	return f.remove()
}
