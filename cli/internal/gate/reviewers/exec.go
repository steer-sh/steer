// Package reviewers holds the reviewer providers the commit gate can drive: agy,
// Codex, `claude -p` (default), Pi, Copilot CLI, and an OpenAI-compatible endpoint.
// Each turns one prompt into one raw run; the engine classifies and pools them.
package reviewers

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/steer-sh/steer-cli/internal/gate"
	"github.com/steer-sh/steer-cli/internal/procgroup"
)

// runProcess executes argv with cwd set to the repo and returns stdout, stderr and a
// terminal outcome when the process itself failed.
//
// The reviewer runs in its OWN process group and the timeout signals the group, not the
// child: the stdlib default kills only the immediate child PID, and a reviewer CLI spawns
// children that would outlive it holding a model call open.
func runProcess(ctx context.Context, cwd string, argv []string, stdin string) (stdout, stderr string, raw gate.RawRun, failed bool) {
	return runProcessEnv(ctx, cwd, argv, stdin, nil)
}

// runProcessEnv is runProcess with the process's environment; nil inherits this one.
func runProcessEnv(ctx context.Context, cwd string, argv []string, stdin string, env []string) (stdout, stderr string, raw gate.RawRun, failed bool) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = env
	procgroup.Set(cmd)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf

	err := cmd.Run()
	stdout, stderr = out.String(), errBuf.String()
	switch {
	case err == nil:
		return stdout, stderr, gate.RawRun{}, false
	case ctx.Err() != nil:
		return stdout, stderr, gate.RawRun{
			Outcome: gate.OutcomeTimeout,
			Detail:  "no response before the deadline",
		}, true
	default:
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout, stderr, gate.RawRun{
				Outcome: gate.OutcomeExit,
				Detail:  "rc=" + strconv.Itoa(exitErr.ExitCode()) + " " + stderrTail(stderr),
			}, true
		}
		return stdout, stderr, gate.RawRun{
			Outcome: gate.OutcomeSpawn,
			Detail:  err.Error(),
		}, true
	}
}

// stderrTailChars bounds, in bytes, the stderr a run's detail keeps: inside the
// ledger's byte limit on a detail, with room for the exit code.
const stderrTailChars = 240

// stderrTail keeps the end of a reviewer's stderr. A CLI writes its banner and the
// echoed prompt first and its error last, so a head cut drops the cause.
func stderrTail(stderr string) string {
	text := strings.TrimSpace(stderr)
	if len(text) <= stderrTailChars {
		return text
	}
	start := len(text) - stderrTailChars
	tail := text[start:]
	if text[start-1] != '\n' {
		if i := strings.IndexByte(tail, '\n'); i >= 0 && i < len(tail)-1 {
			tail = tail[i+1:]
		}
	}
	for tail != "" && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return "…" + strings.TrimSpace(tail)
}

// stderrCause is the line of a reviewer's stderr that names why it failed: the first
// line that opens with "Error:", else the first non-empty line that is no warning.
// Copilot opens its stderr in an untrusted checkout with a warning that the checkout's
// hooks were skipped, and follows an error with advice a tail would keep.
func stderrCause(stderr string) string {
	var other string
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Error:"):
			return line
		case other == "" && line != "" && !strings.HasPrefix(line, "Warning:"):
			other = line
		}
	}
	return other
}

// joinCauses joins the non-empty causes, each cut by headCut, once each.
func joinCauses(causes ...string) string {
	var kept []string
	for _, cause := range causes {
		if cause != "" && !slices.Contains(kept, headCut(cause)) {
			kept = append(kept, headCut(cause))
		}
	}
	return strings.Join(kept, "; ")
}

// causeChars bounds, in bytes, each cause a failure detail joins, so two causes
// and the exit code fit inside the ledger's limit on a detail.
const causeChars = 140

// headCut keeps the start of a line, where its cause is, within causeChars bytes.
func headCut(line string) string {
	if len(line) <= causeChars {
		return line
	}
	end := causeChars
	for end > 0 && !utf8.RuneStart(line[end]) {
		end--
	}
	return line[:end] + "…"
}

// childEnv is this process's environment with only the variables keep accepts,
// followed by set.
func childEnv(keep func(name string) bool, set ...string) []string {
	env := make([]string, 0, len(os.Environ())+len(set))
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); keep(name) {
			env = append(env, kv)
		}
	}
	return append(env, set...)
}
