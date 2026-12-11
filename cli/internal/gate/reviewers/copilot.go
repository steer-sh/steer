package reviewers

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/steer-sh/steer-cli/internal/gate"
)

// Copilot reviews through `copilot -p <prompt> --output-format json` under a private
// COPILOT_HOME that the review removes, with session sync off. That home holds no
// user hook, plugin, MCP server, custom instruction or trusted folder, so the
// checkout's own hooks stay untrusted and do not load, and the session it saves goes
// with it. The login comes
// from the system credential store or a token variable. Copilot takes its prompt
// only on the command line: piped stdin is context to it, not the task.
type Copilot struct {
	Model  string
	Effort string
	// Binary defaults to "copilot". Overridable so a test can point at a stub.
	Binary string
}

// copilotReadTools are the only tools a review's model sees. Copilot's other built-in
// tools include subagents, skills, workflows and SQL, which no permission kind covers.
const copilotReadTools = "view,glob,grep"

// copilotDeniedTools are the permission kinds a review is also denied: every kind but
// read. A deny rule outranks any allow rule.
var copilotDeniedTools = []string{"shell", "write", "memory", "url"}

func NewCopilot(model, effort string) *Copilot { return &Copilot{Model: model, Effort: effort} }

func (c *Copilot) Name() string { return "copilot" }

// ModelLabel is the label the instrument records; an unset model means Copilot's own
// choice, which the run's ResponseModel names.
func (c *Copilot) ModelLabel() string {
	if c.Model != "" {
		return c.Model
	}
	return "copilot-default"
}

func (c *Copilot) binary() string {
	if c.Binary != "" {
		return c.Binary
	}
	return "copilot"
}

func (c *Copilot) Review(ctx context.Context, prompt, cwd string) gate.RawRun {
	home, err := os.MkdirTemp("", "steer-review-copilot-*")
	if err != nil {
		return gate.RawRun{Outcome: gate.OutcomeSpawn, Detail: "make the Copilot home: " + err.Error()}
	}
	defer os.RemoveAll(home)
	usageFile := filepath.Join(home, "usage.json")
	argv := []string{c.binary(), "-p", prompt, "--output-format", "json", "--no-custom-instructions",
		"--disable-builtin-mcps", "--no-ask-user", "--sync-session=off", "--available-tools=" + copilotReadTools,
		"--usage-output-file", usageFile}
	for _, kind := range copilotDeniedTools {
		argv = append(argv, "--deny-tool="+kind)
	}
	if c.Model != "" {
		argv = append(argv, "--model", c.Model)
	}
	if c.Effort != "" {
		argv = append(argv, "--reasoning-effort", c.Effort)
	}
	stdout, stderr, raw, failed := runProcessEnv(ctx, cwd, argv, "", copilotEnv(home))
	stream, parsed := parseCopilotStream(stdout)
	usage := readCopilotUsage(usageFile)
	if failed {
		if raw.Outcome == gate.OutcomeExit {
			if cause := joinCauses(stream.failure, stderrCause(stderr)); cause != "" {
				code, _, _ := strings.Cut(raw.Detail, " ")
				raw.Detail = code + " " + cause
			}
		}
		raw.Usage = usage
		return raw
	}
	if !parsed && strings.TrimSpace(stdout) != "" {
		return gate.RawRun{Outcome: gate.OutcomeUnparseable, Detail: strings.TrimSpace(stdout)}
	}
	status, detail := "SUCCESS", ""
	switch {
	case stream.failure != "":
		status, detail = "ERROR", joinCauses(stream.failure, stderrCause(stderr))
	case stream.exitCode == nil:
		status, detail = "ERROR", joinCauses("the stream ended without a result", stderrCause(stderr))
	case *stream.exitCode != 0:
		status, detail = "ERROR", joinCauses("the result reports a failed session", stderrCause(stderr))
	}
	return gate.RawRun{
		Response:      strings.TrimSpace(stream.reply),
		Status:        status,
		Error:         detail,
		Usage:         usage,
		ResponseModel: stream.responseModel,
	}
}

// copilotDroppedEnv are the variables a review does not inherit: COPILOT_ALLOW_ALL
// trusts the working directory, which loads the checkout's hooks, and the other two
// add the operator's instruction and skill directories.
var copilotDroppedEnv = []string{"COPILOT_HOME", "COPILOT_ALLOW_ALL", "COPILOT_CUSTOM_INSTRUCTIONS_DIRS",
	"COPILOT_SKILLS_DIRS"}

// copilotPromptModePrefix starts the variables that opt a prompt-mode session into
// the checkout's hooks, MCP servers and extensions; a review inherits none of them.
const copilotPromptModePrefix = "GITHUB_COPILOT_PROMPT_MODE_"

// copilotEnv is this process's environment without copilotDroppedEnv or a prompt-mode
// opt-in, with COPILOT_HOME set to home.
func copilotEnv(home string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(copilotDroppedEnv, name) && !strings.HasPrefix(name, copilotPromptModePrefix) {
			env = append(env, kv)
		}
	}
	return append(env, "COPILOT_HOME="+home)
}

// stderrCause is the line of Copilot's stderr that names why it failed: the first
// line that opens with "Error:", else the first non-empty line that is no warning.
// A run in an untrusted checkout opens its stderr with a warning that the checkout's
// hooks were skipped, and Copilot follows an error with advice a tail would keep.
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

// copilotCauseChars bounds, in bytes, each cause a failure detail joins, so two causes
// and the exit code fit inside the ledger's limit on a detail.
const copilotCauseChars = 140

// headCut keeps the start of a line, where its cause is, within copilotCauseChars bytes.
func headCut(line string) string {
	if len(line) <= copilotCauseChars {
		return line
	}
	end := copilotCauseChars
	for end > 0 && !utf8.RuneStart(line[end]) {
		end--
	}
	return line[:end] + "…"
}

// copilotEvent is one line of `copilot --output-format json`, with only the fields
// the reviewer reads.
type copilotEvent struct {
	Type string `json:"type"`
	// AgentID is set on a subagent's events.
	AgentID string `json:"agentId"`
	Data    *struct {
		Content string `json:"content"`
		Model   string `json:"model"`
		Message string `json:"message"`
	} `json:"data"`
	ExitCode *int `json:"exitCode"`
}

// copilotStream is what a Copilot run printed: the last assistant message's text and
// model, the message of its session error, and the exit code its result reports.
type copilotStream struct {
	reply         string
	responseModel string
	failure       string
	exitCode      *int
}

// parseCopilotStream reads the JSON Lines of a Copilot run, skipping event types it
// does not know. parsed is false when no line is an event. An assistant message that
// only requests tools has no content, so the reply is the last one that has some,
// from the main agent rather than a subagent.
func parseCopilotStream(stdout string) (stream copilotStream, parsed bool) {
	parsed = scanEvents(stdout, func(e *copilotEvent) string { return e.Type }, func(event *copilotEvent) {
		switch event.Type {
		case "assistant.message":
			if event.AgentID == "" && event.Data != nil && strings.TrimSpace(event.Data.Content) != "" {
				stream.reply = event.Data.Content
				stream.responseModel = event.Data.Model
			}
		case "session.error":
			stream.failure = "a session.error with no message"
			if event.Data != nil && event.Data.Message != "" {
				stream.failure = event.Data.Message
			}
		case "result":
			stream.exitCode = event.ExitCode
		}
	})
	return stream, parsed
}
