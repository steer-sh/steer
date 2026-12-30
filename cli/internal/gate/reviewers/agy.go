package reviewers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/steer-sh/steer-cli/internal/gate"
)

// Agy reviews through `agy --agent steer-reviewer --sandbox` with the prompt on stdin as
// stream-json, under a private HOME that the review removes. That home holds only a
// copy of the agy login, agySettings and the agent, which keeps read_file and the
// run_command rules agySettings allows. Those reads are not confined to the repository.
type Agy struct {
	Model  string
	Effort string
	// Binary defaults to "agy". Overridable so a test can point at a stub.
	Binary string
	// LoginHome is the home the agy login is copied from; empty means the user's.
	LoginHome string
}

// agyTimeoutMargin keeps agy's own wall clock above the panel's.
const agyTimeoutMargin = 60 * time.Second

// agyAgent is the agent a review runs as, defined in the private home.
const agyAgent = "steer-reviewer"

// agyLogin is the agy login file, relative to a home.
var agyLogin = filepath.Join(".gemini", "antigravity-cli", "antigravity-oauth-token")

// agyShellMeta are the characters that redirect, substitute or join commands.
const agyShellMeta = "[;&|`$><\\r\\n]"

// agyAllowedCommands are the commands a review may run, with arguments that carry no
// agyShellMeta; agy matches each simple command of a pipe or list whole, and refuses
// git in any pipe or list. agy checks a word before the shell unquotes, globs or
// brace-expands it, so a flag rule holds only where those cannot occur: the first
// commands write and run nothing whatever their arguments, and git's arguments carry
// no quote, backslash, glob or brace.
var agyAllowedCommands = []string{
	`^(grep|ls|cat|wc|head|tail|cut|tr|nl|diff|stat|pwd|realpath|basename|dirname)(\s+` + agyArgs + `)?$`,
	`^git(\s+(-C\s+` + agyGitWord + `|--no-pager))*\s+(status|log|show|diff|ls-files|rev-parse|blame)(\s+` + agyGitWord + `)*$`,
}

// agyArgs is a run of arguments with no agyShellMeta, and agyGitWord one git argument
// that the shell cannot change.
const (
	agyArgs    = "[^;&|`$><\\r\\n]+"
	agyGitWord = "[^;&|`$><\\r\\n\\s'\"\\\\*?\\[\\]{}]+"
)

// agyDeniedCommands outrank agyAllowedCommands. The first four hold the allowed
// commands to reads: shell metacharacters, git's flags that write a file or hand one to
// another program, and tail's follow, which never returns: GNU tail takes --f for
// --follow, and a tail argument with a quote, backslash, glob or brace could become a
// follow flag once the shell changes it. The last three name what a review tends to try
// and no rule allows, because agy returns a denied command's error to the model but
// ends the turn at a command no rule matches.
var agyDeniedCommands = []string{
	`.*` + agyShellMeta + `.*`,
	`^git\s.*--(ext-diff|textconv|output).*`,
	`^tail(\s.*)?\s(-[a-zA-Z]*[fF]|--f).*`,
	`^tail\s.*['"\\*?\[\]{}].*`,
	`^git\s.*['"\\*?\[\]{}].*`,
	`^(find|rg|sed|awk|sort|uniq|xargs|file|tree|echo|cd|which|test|python3?|go)(\s.*)?$`,
	`^git(\s+(-C\s+\S+|--no-pager))*\s+grep(\s.*)?$`,
}

func NewAgy(model, effort string) *Agy { return &Agy{Model: model, Effort: effort} }

func (a *Agy) Name() string { return "agy" }

// ModelLabel is the pin the instrument records.
func (a *Agy) ModelLabel() string {
	if a.Model != "" {
		return a.Model
	}
	return "agy-default"
}

// agyPromptLimit is the most prompt bytes a review sends. agy cuts a longer user
// message near 192,000 bytes and reports nothing, and the prompt's end holds the
// output format.
const agyPromptLimit = 160_000

// MaxPromptBytes keeps the whole prompt under the length at which agy cuts it.
func (a *Agy) MaxPromptBytes() int { return agyPromptLimit }

func (a *Agy) binary() string {
	if a.Binary != "" {
		return a.Binary
	}
	return "agy"
}

func (a *Agy) Review(ctx context.Context, prompt, cwd string) gate.RawRun {
	home, err := os.MkdirTemp("", "steer-review-agy-*")
	if err != nil {
		return gate.RawRun{Outcome: gate.OutcomeSpawn, Detail: "make the agy home: " + err.Error()}
	}
	defer os.RemoveAll(home)
	if err := a.writeHome(home, cwd); err != nil {
		return gate.RawRun{Outcome: gate.OutcomeSpawn, Detail: "write the agy home: " + err.Error()}
	}
	argv := []string{a.binary()}
	if a.Model != "" {
		argv = append(argv, "--model", a.Model)
	}
	if a.Effort != "" {
		argv = append(argv, "--effort", a.Effort)
	}
	// agy's own print-timeout must not be the shorter clock: the panel's deadline is
	// the authoritative one.
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			argv = append(argv, "--print-timeout", (remaining + agyTimeoutMargin).Round(time.Second).String())
		}
	}
	argv = append(argv, "--agent", agyAgent, "--mode", "accept-edits", "--sandbox", "--disable-slash-commands",
		"--input-format", "stream-json", "--output-format", "stream-json")
	message, err := json.Marshal(map[string]any{"event": "user", "message": map[string]string{"content": prompt}})
	if err != nil {
		return gate.RawRun{Outcome: gate.OutcomeSpawn, Detail: "encode the prompt: " + err.Error()}
	}
	env := childEnv(func(name string) bool { return name != "HOME" }, "HOME="+home)
	stdout, stderr, raw, failed := runProcessEnv(ctx, cwd, argv, string(message)+"\n", env)
	stream, parsed := parseAgyStream(stdout)
	if failed {
		if raw.Outcome == gate.OutcomeExit && stream.result != nil {
			raw.Usage = stream.result.Usage.tokenUsage()
		}
		return raw
	}
	if !parsed || stream.result == nil {
		detail := strings.TrimSpace(stdout)
		if detail == "" {
			detail = strings.TrimSpace(stderr)
		}
		return gate.RawRun{Outcome: gate.OutcomeUnparseable, Detail: detail}
	}
	reply := stream.result
	detail := stringify(reply.Error)
	// agy ends a turn whose call no rule allows with an empty SUCCESS response; the
	// refused call and agy's stderr say why.
	if strings.TrimSpace(reply.Response) == "" {
		detail = joinCauses(detail, stream.refusal, stderrCause(stderr))
	}
	return gate.RawRun{
		Response:      reply.Response,
		Status:        reply.Status,
		Error:         detail,
		Usage:         reply.Usage.tokenUsage(),
		ResponseModel: stream.model,
	}
}

// writeHome writes the private home: the login copied from the operator's home when
// there is one, agySettings, and the agent that names cwd as the repository.
func (a *Agy) writeHome(home, cwd string) error {
	loginHome := a.LoginHome
	if loginHome == "" {
		loginHome, _ = os.UserHomeDir()
	}
	if login, err := os.ReadFile(filepath.Join(loginHome, agyLogin)); err == nil {
		if err := writePrivate(filepath.Join(home, agyLogin), login); err != nil {
			return err
		}
	}
	settings, err := json.MarshalIndent(agySettings(), "", "  ")
	if err != nil {
		return err
	}
	if err := writePrivate(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"), settings); err != nil {
		return err
	}
	return writePrivate(filepath.Join(home, ".gemini", "config", "agents", agyAgent, "agent.md"), []byte(agyAgentFile(cwd)))
}

// agySettings is the settings.json of a review's home.
func agySettings() map[string]any {
	rules := func(patterns []string) []string {
		out := make([]string, len(patterns))
		for i, p := range patterns {
			out[i] = "command(regex:" + p + ")"
		}
		return out
	}
	return map[string]any{
		"agentMode":               "accept-edits",
		"toolPermission":          "request-review",
		"allowNonWorkspaceAccess": false,
		"enableTerminalSandbox":   true,
		"permissions": map[string]any{
			"allow": rules(agyAllowedCommands),
			"deny":  rules(agyDeniedCommands),
		},
	}
}

// agyAgentFile is the steer-reviewer agent: agy's default components and the
// operator's customizations dropped, read_file and run_command kept.
func agyAgentFile(cwd string) string {
	return "---\nname: " + agyAgent + "\ndescription: Read-only code reviewer\nmainAgent: true\nsubagent: false\n" +
		"excludeDefaultComponents: true\ninheritCustomizations: false\ntools:\n  - view_file\n  - run_command\n---\n" +
		"Your working directory is the repository under review, `" + cwd + "`. Give read_file absolute paths " +
		"under it and commands relative paths. Commands that run: grep, ls, cat, head, tail, wc, " +
		"cut, tr, nl, diff, stat, pwd, realpath, basename and dirname, alone or in a pipe of these commands; and git " +
		"status, log, show, diff, ls-files, rev-parse and blame, alone only. Never put git in a pipe or a list: " +
		"`git ls-files | grep name` is refused. Never give git or tail a quote, backslash, wildcard or brace: " +
		"`git ls-files *name*` is refused. Search text with `grep -rn pattern dir` or `grep -rln pattern dir`, " +
		"list files with `git ls-files dir`, and find a file by name with `ls -R dir | grep name`. Any other " +
		"command (find, rg, sed, sort), a redirect or a substitution is refused. A refused command can end your " +
		"turn with no review.\n" +
		agyFormatReminder
}

// agyFormatReminder states the reply format the commit and the branch prompt share. It
// is in the agent file because a prompt agy cuts loses its end, where the format is.
const agyFormatReminder = `
Your reply is read by a program. When the message asks for DECISION lines, reply as it says and ignore the form
below. Otherwise reply with findings alone, each in exactly this form, the first line at column 0:

[1] SEVERITY: BLOCKING, SUBSTANTIVE or NITPICK
    FILE: path/to/file
    CLAIM: one sentence.
    FAILS WHEN: the concrete scenario.

Add a line after FAILS WHEN only where the prompt asks for one. If there is no real problem, reply with exactly: NO FINDINGS
`

// writePrivate writes data to path, readable by the owner alone, making its directories.
func writePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// agyEvent is one line of `agy --output-format stream-json`, with only the fields the
// reviewer reads.
type agyEvent struct {
	Event string `json:"event"`
	Init  *struct {
		Model string `json:"model"`
	} `json:"init"`
	StepUpdate *struct {
		State    string `json:"state"`
		ToolInfo *struct {
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"tool_info"`
	} `json:"step_update"`
	Result *agyReply `json:"result"`
}

// agyReply is the result event's body.
type agyReply struct {
	Response string    `json:"response"`
	Status   string    `json:"status"`
	Error    any       `json:"error"`
	Usage    *agyUsage `json:"usage"`
}

// agyStream is what an agy run printed: its result, the model its init names, and the
// message of the last failed tool step.
type agyStream struct {
	result  *agyReply
	model   string
	refusal string
}

// parseAgyStream reads the JSON Lines of an agy run, skipping event types it does not
// know. parsed is false when no line is an event.
func parseAgyStream(stdout string) (stream agyStream, parsed bool) {
	parsed = scanEvents(stdout, func(e *agyEvent) string { return e.Event }, func(event *agyEvent) {
		switch {
		case event.Event == "init" && event.Init != nil:
			stream.model = event.Init.Model
		case event.Event == "step_update" && event.StepUpdate != nil && event.StepUpdate.State == "ERROR" &&
			event.StepUpdate.ToolInfo != nil && event.StepUpdate.ToolInfo.Error != nil:
			stream.refusal = event.StepUpdate.ToolInfo.Error.Message
		case event.Event == "result" && event.Result != nil:
			stream.result = event.Result
		}
	})
	return stream, parsed
}

func stringify(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(encoded)
	}
}
