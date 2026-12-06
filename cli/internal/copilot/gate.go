package copilot

import (
	"errors"

	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/shellword"
	"github.com/steer-sh/steer-cli/internal/steerbin"
)

// GateFileName is the global hook file that registers the commit gate.
const GateFileName = "steer-commit-gate.json"

// GateArgs is the command line the gate hook passes steer: Claude Code's review,
// whose payload and reply Copilot CLI speaks under PreToolUse. It stands aside
// where a repository's Claude Code project gate, which Copilot also runs, is
// registered.
const GateArgs = "commit-gate review --unless-project-gate"

// gateFile is the global hook file that runs the commit gate.
var gateFile = ownedFile{name: GateFileName, matcher: claude.CommitGateMatcher, timed: true,
	runs: isGateCommand, owns: isGateCommand}

// isGateCommand reports a command whose first word is steer's own executable and
// whose arguments are exactly the review's.
func isGateCommand(command string) bool {
	_, rest, ok := shellword.Split(command)
	return ok && steerbin.IsSteerCommand(command) && rest == GateArgs
}

// ErrProjectGate refuses a Copilot gate file at project scope: a repository's
// Claude Code registration is the one Copilot CLI runs there.
var ErrProjectGate = errors.New("Copilot CLI's project commit gate is Claude Code's registration")

// GatePath names the global hook file holding the commit gate.
func GatePath() (string, error) { return gateFile.path() }

// GateArming is what the global gate file says about the commit gate.
type GateArming struct {
	// Registered is true when the file holds a hook running the gate.
	Registered bool
	// Matcher is the tool-name pattern the hook carries.
	Matcher string
	// Timeout is the hook's timeoutSec; zero means Copilot CLI's default applies.
	Timeout int
	// Command is the registered command verbatim.
	Command string
	// Path is the gate file.
	Path string
	// Owned is true when the file holds only the hook Steer writes, so Steer may
	// rewrite or delete it.
	Owned bool
}

// Effective reports whether the hook runs on a Bash tool call.
func (a GateArming) Effective() bool {
	return a.Registered && a.Matcher == claude.CommitGateMatcher
}

// CommitGateArming reads the gate at scope. Project scope is Claude Code's
// registration, so it reads as no Copilot registration there; an unreadable file
// reads as none too.
func CommitGateArming(scope string) GateArming {
	path, _ := GatePath()
	if isProject(scope) {
		return GateArming{}
	}
	hook, timeout, ok, err := gateFile.registered()
	if err != nil || !ok {
		return GateArming{Path: path}
	}
	owned, _ := gateFile.sole()
	return GateArming{Registered: true, Matcher: hook.Matcher, Timeout: timeout, Command: hook.Bash, Path: path, Owned: owned}
}

// RegisterCommitGate writes the global gate file whole, with one PreToolUse hook
// running command under timeout seconds, and returns its path. It refuses a file
// holding anything Steer did not write.
func RegisterCommitGate(scope, command string, timeout int) (string, error) {
	if isProject(scope) {
		return "", ErrProjectGate
	}
	return gateFile.write(command, timeout)
}

// RemoveCommitGate deletes the global gate file Steer owns, and reports whether
// one was there.
func RemoveCommitGate(scope string) (string, bool, error) {
	if isProject(scope) {
		return "", false, ErrProjectGate
	}
	return gateFile.remove()
}
