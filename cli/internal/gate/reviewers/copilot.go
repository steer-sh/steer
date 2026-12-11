package reviewers

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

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

// copilotDeniedTools are the permission kinds a review is denied: every kind but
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
		"--disable-builtin-mcps", "--no-ask-user", "--sync-session=off", "--usage-output-file", usageFile}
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
			note := stream.failure
			if note == "" && !strings.Contains(raw.Detail, firstLine(stderr)) {
				note = firstLine(stderr)
			}
			raw.Detail = withReplyText(raw.Detail, note)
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
		status, detail = "ERROR", stream.failure
	case stream.exitCode == nil:
		status, detail = "ERROR", "the stream ended without a result"
	case *stream.exitCode != 0:
		status, detail = "ERROR", "the result reports a failed session"
	}
	if status == "ERROR" && detail == "" {
		detail = stderrTail(stderr)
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

// firstLine is the first non-empty line of text. Copilot opens its stderr with the
// cause of a failed start and follows it with advice, which a tail would keep instead.
func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// copilotEvent is one line of `copilot --output-format json`, with only the fields
// the reviewer reads.
type copilotEvent struct {
	Type string `json:"type"`
	Data *struct {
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
// only requests tools has no content, so the reply is the last one that has some.
func parseCopilotStream(stdout string) (stream copilotStream, parsed bool) {
	parsed = scanEvents(stdout, func(e *copilotEvent) string { return e.Type }, func(event *copilotEvent) {
		switch event.Type {
		case "assistant.message":
			if event.Data != nil && strings.TrimSpace(event.Data.Content) != "" {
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
