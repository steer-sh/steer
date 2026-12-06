package copilot

import (
	"errors"

	"github.com/steer-sh/steer-cli/internal/claude"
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
var gateFile = ownedFile{name: GateFileName, event: preToolUse, matcher: claude.CommitGateMatcher, timed: true,
	runs: isGateCommand, owns: isGateCommand}

// isGateCommand reports a command whose first word is steer's own executable and
// whose arguments are exactly the review's.
func isGateCommand(command string) bool { return steerbin.RunsExactly(command, GateArgs) }

// ErrProjectGate refuses a Copilot gate file at project scope: a repository's
// Claude Code registration is the one Copilot CLI runs there.
var ErrProjectGate = errors.New("Copilot CLI's project commit gate is Claude Code's registration")

// GatePath names the global hook file holding the commit gate.
func GatePath() (string, error) { return gateFile.path() }

// CommitGateArming reads the gate at scope. Project scope is Claude Code's
// registration, so it reads as no Copilot registration there; an unreadable file
// reads as none too.
func CommitGateArming(scope string) Arming { return gateFile.arming(scope) }

// RegisterCommitGate writes the global gate file whole, with one PreToolUse hook
// running command under timeout seconds, and returns its path. It refuses a file
// holding anything Steer did not write.
func RegisterCommitGate(scope, command string, timeout int) (string, error) {
	return gateFile.register(scope, command, timeout, ErrProjectGate)
}

// RemoveCommitGate deletes the global gate file Steer owns, and reports whether
// one was there.
func RemoveCommitGate(scope string) (string, bool, error) {
	return gateFile.unregister(scope, ErrProjectGate)
}
