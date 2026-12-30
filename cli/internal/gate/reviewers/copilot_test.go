package reviewers

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/gate"
)

// cliStub is a fake reviewer CLI. It records its argv, stdin, the variable homeVar
// names, a copy of that home and the names of its environment, runs extra, prints
// stream to stdout and errText to stderr, and exits with exit.
type cliStub struct {
	binary, dir string
}

func newCLIStub(t *testing.T, name, homeVar, stream, errText string, exit int, extra string) cliStub {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub is a shell script")
	}
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("stream", stream)
	write("stderr", errText)
	script := `#!/bin/sh
D='` + dir + `'
printf '%s\n' "$@" > "$D/argv"
cat > "$D/stdin"
printf '%s' "$` + homeVar + `" > "$D/home"
cp -R "$` + homeVar + `" "$D/homecopy"
env | sed 's/=.*//' | sort > "$D/env"
` + extra + `
cat "$D/stream"
cat "$D/stderr" >&2
exit ` + strconv.Itoa(exit) + "\n"
	write(name, script)
	if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	return cliStub{binary: filepath.Join(dir, name), dir: dir}
}

func (s cliStub) read(t *testing.T, name string) string {
	t.Helper()
	return readStubFile(t, s.dir, name)
}

// copilotStub is a cliStub for copilot that also writes usage to the path
// --usage-output-file names when usage is not empty.
type copilotStub struct{ cliStub }

func newCopilotStub(t *testing.T, stream, usage, errText string, exit int) copilotStub {
	t.Helper()
	stub := newCLIStub(t, "copilot", "COPILOT_HOME", stream, errText, exit, `prev=
for a in "$@"; do
  if [ "$prev" = --usage-output-file ] && [ -s "$D/usage" ]; then cp "$D/usage" "$a"; fi
  prev=$a
done`)
	if err := os.WriteFile(filepath.Join(stub.dir, "usage"), []byte(usage), 0o644); err != nil {
		t.Fatal(err)
	}
	return copilotStub{stub}
}

func (s copilotStub) review(t *testing.T, model, effort string) gate.RawRun {
	t.Helper()
	reviewer := NewCopilot(model, effort)
	reviewer.Binary = s.binary
	return reviewer.Review(context.Background(), "PROMPT", t.TempDir())
}

// copilotAuthStderr is what Copilot prints when it finds no login: the cause first,
// then more advice than a stderr tail keeps.
const copilotAuthStderr = "Error: No authentication information found.\n\n" +
	"Copilot can be authenticated with GitHub using an OAuth Token or a Fine-Grained Personal Access Token.\n\n" +
	"To authenticate, you can use any of the following methods:\n" +
	"  • Start 'copilot' and run the '/login' command\n" +
	"  • Set the COPILOT_GITHUB_TOKEN, GH_TOKEN, or GITHUB_TOKEN environment variable\n" +
	"  • Run 'gh auth login' to authenticate with the GitHub CLI\n"

// copilotTrustWarning is the line Copilot opens its stderr with in a checkout whose
// hooks it skipped because the folder is not trusted.
const copilotTrustWarning = "Warning: Skipped repository hooks (.github/hooks, repository settings) because " +
	"the folder \"/repo\" is not trusted.\n"

const copilotResultOK = `{"type":"result","exitCode":0,"usage":{"premiumRequests":1}}`

func copilotMessage(content, model string) string {
	return `{"type":"assistant.message","data":{"content":"` + content + `","model":"` + model + `","toolRequests":[]}}`
}

// The review runs under a private COPILOT_HOME that replaces the operator's and is
// removed afterwards, without the operator's trust, instruction, skill or prompt-mode
// opt-in variables, with session sync off, the prompt as -p's argument and every
// permission kind but read denied. The model and effort reach Copilot as --model and
// --reasoning-effort. The stub records variable names only, so no value is printed.
func TestCopilotRendersAReadOnlyArgvUnderAPrivateHome(t *testing.T) {
	t.Setenv("COPILOT_HOME", "/operator/copilot")
	t.Setenv("COPILOT_ALLOW_ALL", "true")
	t.Setenv("COPILOT_CUSTOM_INSTRUCTIONS_DIRS", "/operator/instructions")
	t.Setenv("COPILOT_SKILLS_DIRS", "/operator/skills")
	t.Setenv("COPILOT_MODEL", "operator-model")
	t.Setenv("GITHUB_COPILOT_PROMPT_MODE_REPO_HOOKS", "true")
	base := []string{"-p", "PROMPT", "--output-format", "json", "--no-custom-instructions",
		"--disable-builtin-mcps", "--no-ask-user", "--sync-session=off", "--available-tools=view,glob,grep",
		"--usage-output-file", "USAGE",
		"--deny-tool=shell", "--deny-tool=write", "--deny-tool=memory", "--deny-tool=url"}
	cases := []struct {
		model, effort string
		tail          []string
	}{
		{"gpt-6-luna", "high", []string{"--model", "gpt-6-luna", "--reasoning-effort", "high"}},
		{"", "", nil},
	}
	for _, c := range cases {
		stub := newCopilotStub(t, copilotMessage("NO FINDINGS", "m")+"\n"+copilotResultOK, "", "", 0)
		if run := stub.review(t, c.model, c.effort); run.Status != "SUCCESS" {
			t.Fatalf("Review = %#v; want SUCCESS", run)
		}
		home, err := os.ReadFile(filepath.Join(stub.dir, "home"))
		if err != nil {
			t.Fatal(err)
		}
		if string(home) == "/operator/copilot" || !filepath.IsAbs(string(home)) {
			t.Fatalf("COPILOT_HOME = %q; want a private absolute directory", home)
		}
		if _, err := os.Stat(string(home)); !os.IsNotExist(err) {
			t.Fatalf("COPILOT_HOME %s outlived the review: %v", home, err)
		}
		env := strings.Fields(stub.read(t, "env"))
		for _, name := range []string{"COPILOT_ALLOW_ALL", "COPILOT_CUSTOM_INSTRUCTIONS_DIRS", "COPILOT_SKILLS_DIRS",
			"GITHUB_COPILOT_PROMPT_MODE_REPO_HOOKS"} {
			if slices.Contains(env, name) {
				t.Fatalf("Copilot inherited %s", name)
			}
		}
		if !slices.Contains(env, "COPILOT_MODEL") {
			t.Fatal("Copilot lost the operator's COPILOT_MODEL")
		}
		argv := recordedArgv(t, filepath.Join(stub.dir, "argv"))
		for i := range argv {
			if i > 0 && argv[i-1] == "--usage-output-file" {
				if filepath.Dir(argv[i]) != string(home) {
					t.Fatalf("usage file %s is outside COPILOT_HOME %s", argv[i], home)
				}
				argv[i] = "USAGE"
			}
		}
		assertArgv(t, argv, append(append([]string{}, base...), c.tail...))
	}
}

// A tool-requesting assistant message has no content, so the reply is the last
// message that has some. Only a stream with a zero-exit result and no session error
// is a SUCCESS.
func TestCopilotSucceedsOnlyOnACleanResult(t *testing.T) {
	toolTurn := `{"type":"assistant.message","data":{"content":"","model":"m","toolRequests":[{"name":"view"}]}}`
	sessionError := `{"type":"session.error","data":{"errorType":"query","message":"Execution failed: rate limited"}}`
	cases := []struct {
		name, stream, stderr string
		exit                 int
		status, response     string
		errorHas             string
		outcome              gate.RunOutcome
	}{
		{name: "tool turns then answer", stream: toolTurn + "\n" + copilotMessage("NO FINDINGS", "m") + "\n" + copilotResultOK,
			status: "SUCCESS", response: "NO FINDINGS"},
		{name: "session error on a zero exit", stream: sessionError + "\n" + copilotResultOK,
			status: "ERROR", errorHas: "rate limited"},
		{name: "session error with no message", stream: `{"type":"session.error","data":{"errorType":"query"}}` + "\n" + copilotResultOK,
			status: "ERROR", errorHas: "session.error with no message"},
		{name: "no result", stream: copilotMessage("NO FINDINGS", "m"),
			status: "ERROR", response: "NO FINDINGS", errorHas: "without a result"},
		{name: "failed result", stream: copilotMessage("partial", "m") + "\n" + `{"type":"result","exitCode":1}`,
			status: "ERROR", response: "partial", errorHas: "failed session"},
		{name: "exit names the session error", stream: sessionError + "\n" + `{"type":"result","exitCode":1}`, exit: 1,
			outcome: gate.OutcomeExit, errorHas: "rc=1 Execution failed: rate limited"},
		{name: "exit names the error line, not the warning before it", exit: 1, stream: `{"type":"result","exitCode":1}`,
			stderr:  copilotTrustWarning + copilotAuthStderr,
			outcome: gate.OutcomeExit, errorHas: "rc=1 Error: No authentication information found."},
		{name: "exit names the session error and the stderr error", exit: 1,
			stream:  `{"type":"session.error","data":{}}` + "\n" + `{"type":"result","exitCode":1}`,
			stderr:  copilotTrustWarning + copilotAuthStderr,
			outcome: gate.OutcomeExit, errorHas: "rc=1 a session.error with no message; Error: No authentication information found."},
		{name: "exit keeps the start of a long error line", exit: 1, stream: `{"type":"result","exitCode":1}`,
			stderr:  "Error: " + strings.Repeat("x", 400) + " END\n",
			outcome: gate.OutcomeExit, errorHas: "rc=1 Error: xxx"},
		{name: "no result names the stderr error", stream: copilotMessage("NO FINDINGS", "m"),
			stderr: copilotTrustWarning + "Error: connection reset\n",
			status: "ERROR", response: "NO FINDINGS", errorHas: "without a result; Error: connection reset"},
		{name: "a zero-exit session error keeps the stderr error", stream: `{"type":"session.error","data":{"message":"Execution failed"}}` +
			"\n" + copilotResultOK, stderr: "Error: quota exceeded\n",
			status: "ERROR", errorHas: "Execution failed; Error: quota exceeded"},
		{name: "a subagent message after the reply is not the reply",
			stream: copilotMessage("NO FINDINGS", "m") + "\n" +
				`{"type":"assistant.message","agentId":"sub-1","data":{"content":"subagent note","model":"s"}}` + "\n" + copilotResultOK,
			status: "SUCCESS", response: "NO FINDINGS"},
		{name: "not JSON", stream: "Error: something", outcome: gate.OutcomeUnparseable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			run := newCopilotStub(t, c.stream, "", c.stderr, c.exit).review(t, "", "")
			got := run.Error
			if c.outcome == gate.OutcomeExit {
				got = run.Detail
			}
			if run.Outcome != c.outcome || run.Status != c.status || run.Response != c.response ||
				!strings.Contains(got, c.errorHas) {
				t.Fatalf("Review = %#v", run)
			}
		})
	}
}

// The usage file sums every model the session called, and its inputTokens already
// includes the cache reads. The answering model is the last message's.
func TestCopilotUsageSumsEveryModelFromTheUsageFile(t *testing.T) {
	usage := `{"totalPremiumRequestCost":1,"modelMetrics":{
"m1":{"usage":{"inputTokens":82012,"outputTokens":865,"cacheReadTokens":62976,"cacheWriteTokens":0,"reasoningTokens":373}},
"m2":{"usage":{"inputTokens":100,"outputTokens":10,"cacheReadTokens":0,"cacheWriteTokens":0,"reasoningTokens":2}}}}`
	stream := copilotMessage("NO FINDINGS", "mai-code-2-flash") + "\n" + copilotResultOK
	run := newCopilotStub(t, stream, usage, "", 0).review(t, "", "")
	u := run.Usage
	if u == nil || u.Input == nil || *u.Input != 82112 || *u.CachedInput != 62976 || *u.Output != 875 ||
		*u.Reasoning != 375 || u.CostUSD != nil {
		t.Fatalf("usage = %+v", u)
	}
	if run.ResponseModel != "mai-code-2-flash" {
		t.Fatalf("ResponseModel = %q", run.ResponseModel)
	}
	if run := newCopilotStub(t, stream, "", "", 0).review(t, "", ""); run.Usage != nil {
		t.Fatalf("usage without a usage file = %+v; want nil", run.Usage)
	}
}

// The prompt Copilot takes on argv fits Linux's single-argument limit with its NUL,
// and macOS's whole-block limit with room for the environment.
func TestCopilotPromptLimitFitsOneArgument(t *testing.T) {
	if got := argvPromptLimit("linux"); got+1 > 128<<10 {
		t.Errorf("linux limit %d does not fit MAX_ARG_STRLEN with its NUL", got)
	}
	if got := argvPromptLimit("darwin"); got > 1<<20-(128<<10) {
		t.Errorf("darwin limit %d leaves under 128 KiB of ARG_MAX for the rest", got)
	}
	if got := gate.PromptLimitOf(NewCopilot("", "")); got != argvPromptLimit(runtime.GOOS) {
		t.Errorf("the Copilot reviewer states a limit of %d, want %d", got, argvPromptLimit(runtime.GOOS))
	}
}
