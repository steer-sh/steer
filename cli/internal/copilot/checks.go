package copilot

import (
	"errors"

	"github.com/steer-sh/steer-cli/internal/steerbin"
)

// RunnerFileName is the global hook file that registers the Stop check runner.
const RunnerFileName = "steer-checks.json"

// RunnerArgs is the command line the runner hook passes steer: Claude Code's Stop
// runner, whose payload and reply Copilot CLI speaks under Stop. It stands aside
// where a repository's Claude Code project runner, which Copilot also runs, is
// registered.
const RunnerArgs = "check hook --harness claude-code --unless-project-runner"

// runnerFile is the global hook file that runs the Stop check runner.
var runnerFile = ownedFile{name: RunnerFileName, event: stop, timed: true,
	runs: isRunnerCommand, owns: isRunnerCommand}

// isRunnerCommand reports a command whose first word is steer's own executable and
// whose arguments are exactly the runner's.
func isRunnerCommand(command string) bool { return steerbin.RunsExactly(command, RunnerArgs) }

// ErrProjectRunner refuses a Copilot runner file at project scope: a repository's
// Claude Code registration is the one Copilot CLI runs there.
var ErrProjectRunner = errors.New("Copilot CLI's project Stop runner is Claude Code's registration")

// CheckRunnerArming reads the Stop runner at scope. Project scope is Claude Code's
// registration, so it reads as no Copilot registration there.
func CheckRunnerArming(scope string) Arming { return runnerFile.arming(scope) }

// RegisterCheckRunner writes the global runner file whole, with one Stop hook
// running command under timeout seconds, and returns its path. It refuses a file
// holding anything Steer did not write.
func RegisterCheckRunner(scope, command string, timeout int) (string, error) {
	return runnerFile.register(scope, command, timeout, ErrProjectRunner)
}

// RemoveCheckRunner deletes the global runner file Steer owns, and reports whether
// one was there.
func RemoveCheckRunner(scope string) (string, bool, error) {
	return runnerFile.unregister(scope, ErrProjectRunner)
}
