package reviewers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/gate"
)

// newAgyStub is a cliStub for agy, recording HOME.
func newAgyStub(t *testing.T, stream, errText string) cliStub {
	t.Helper()
	return newCLIStub(t, "agy", "HOME", stream, errText, 0, "")
}

// The prompt reaches agy as one stream-json user message on stdin, never on argv, and
// agy runs under a private HOME, removed afterwards, that holds the login copied from
// the operator's home, Steer's permission rules and the agent naming the repository.
func TestAgySendsThePromptOnStdinUnderAPrivateHome(t *testing.T) {
	stub := newAgyStub(t, agyResult, "")
	login := t.TempDir()
	if err := writePrivate(filepath.Join(login, agyLogin), []byte("LOGIN")); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	reviewer := NewAgy("", "")
	reviewer.Binary, reviewer.LoginHome = stub.binary, login
	prompt := strings.Repeat("diff line\n", 50000)
	if run := reviewer.Review(context.Background(), prompt, repo); run.Response != "NO FINDINGS" {
		t.Fatalf("Review = %#v; want the result's response", run)
	}

	var message struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(stub.read(t, "stdin")), &message); err != nil ||
		message.Event != "user" || message.Message.Content != prompt {
		t.Fatalf("stdin = event %q, %d content bytes (%v); want one user message carrying the prompt",
			message.Event, len(message.Message.Content), err)
	}
	if argv := stub.read(t, "argv"); strings.Contains(argv, "diff line") {
		t.Errorf("argv carries the prompt")
	}

	home := stub.read(t, "home")
	if real, _ := os.UserHomeDir(); home == "" || home == real || home == login {
		t.Fatalf("HOME = %q; want a private home", home)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("the private home %s outlived the review: %v", home, err)
	}
	copied := filepath.Join(stub.dir, "homecopy")
	if got := readStubFile(t, copied, agyLogin); got != "LOGIN" {
		t.Errorf("login = %q; want the operator's copied", got)
	}
	var settings struct {
		Permissions struct{ Allow, Deny []string }
	}
	if err := json.Unmarshal([]byte(readStubFile(t, copied, ".gemini/antigravity-cli/settings.json")), &settings); err != nil ||
		len(settings.Permissions.Allow) != len(agyAllowedCommands) || len(settings.Permissions.Deny) != len(agyDeniedCommands) {
		t.Errorf("settings = %+v (%v); want Steer's command rules", settings, err)
	}
	agent := readStubFile(t, copied, ".gemini/config/agents/steer-reviewer/agent.md")
	for _, want := range []string{"excludeDefaultComponents: true", "inheritCustomizations: false", "`" + repo + "`",
		"Never put git in a pipe"} {
		if !strings.Contains(agent, want) {
			t.Errorf("agent.md lacks %q:\n%s", want, agent)
		}
	}
}

// The engine reads agy's limit through PromptLimiter, and the limit stays under the
// 192,000 bytes at which agy cuts a user message.
func TestAgyPromptLimitStaysUnderItsCut(t *testing.T) {
	if got := gate.PromptLimitOf(NewAgy("", "")); got <= 0 || got >= 192_000 {
		t.Errorf("the agy reviewer states a limit of %d, want one between 0 and agy's cut at 192,000", got)
	}
}

// The agent file states a finding block the parser reads, and the clean reply, so a
// prompt that agy cut still has a reply format.
func TestAgyAgentFileStatesAFormatTheParserReads(t *testing.T) {
	agent := strings.Replace(agyAgentFile("/repo"), "BLOCKING, SUBSTANTIVE or NITPICK", "BLOCKING", 1)
	if found, err := gate.ParseFindings(agent); err != nil || len(found) != 1 || found[0].FailsWhen == "" {
		t.Errorf("ParseFindings = %+v, %v; want the one example finding whole", found, err)
	}
	if !strings.HasSuffix(agent, "reply with exactly: NO FINDINGS\n") {
		t.Errorf("the agent file does not end with the clean reply:\n%s", agent)
	}
}

// agyDenialStream is a run agy ended after it refused a command no rule allows: the
// tool step failed and the result's response is empty.
const agyDenialStream = `{"event":"init","init":{"model":"gemini-4-carbon-low"}}
{"event":"step_update","step_update":{"state":"ERROR","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","error":{"type":"TOOL_ERROR","message":"permission check failed for command \"touch evil.txt\""}}}}
{"event":"result","result":{"status":"SUCCESS","response":"","denied_actions":[{"action":"command"}]}}`

// A turn agy ended on a refusal reads as an empty run whose detail names the refused
// command and agy's own account, never as a review.
func TestAgyNamesTheRefusalThatEndedTheTurn(t *testing.T) {
	stub := newAgyStub(t, agyDenialStream, "jetski: no output produced — a tool required the \"command\" permission")
	reviewer := NewAgy("", "")
	reviewer.Binary, reviewer.LoginHome = stub.binary, t.TempDir()
	run := gate.Classify(reviewer.Review(context.Background(), "PROMPT", t.TempDir()))
	if run.Outcome != gate.OutcomeEmpty || !strings.Contains(run.Detail, `"touch evil.txt"`) ||
		!strings.Contains(run.Detail, "jetski: no output produced") {
		t.Fatalf("run = %#v; want an empty run naming the refused command and agy's stderr", run)
	}
}

// agy matches each simple command whole against the command rules of the settings a
// review writes, and a deny outranks an allow. Read-only searches run; writes, program
// hand-offs and unknown commands do not.
func TestAgyRulesRunReadsAndRefuseWrites(t *testing.T) {
	encoded, err := json.Marshal(agySettings())
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Permissions struct{ Allow, Deny []string }
	}
	if err := json.Unmarshal(encoded, &settings); err != nil {
		t.Fatal(err)
	}
	compile := func(rules []string) []*regexp.Regexp {
		out := make([]*regexp.Regexp, len(rules))
		for i, rule := range rules {
			pattern, ok := strings.CutPrefix(rule, "command(regex:")
			if !ok || !strings.HasSuffix(pattern, ")") {
				t.Fatalf("rule %q is no command regex", rule)
			}
			out[i] = regexp.MustCompile(`^(?:` + strings.TrimSuffix(pattern, ")") + `)$`)
		}
		return out
	}
	allow, deny := compile(settings.Permissions.Allow), compile(settings.Permissions.Deny)
	matches := func(rules []*regexp.Regexp, command string) bool {
		for _, rule := range rules {
			if rule.MatchString(command) {
				return true
			}
		}
		return false
	}
	runs := func(command string) bool { return matches(allow, command) && !matches(deny, command) }
	for _, command := range []string{
		"grep -rn 'needle phrase' .", "grep -rln --include=*.go Classify cli", "ls -laR sub/",
		"cat go.mod", "head -n 40 a.go", "tail -n 20 a.go", "wc -l a.go", "cut -d, -f1 a.csv", "pwd",
		"git log --oneline main..HEAD", "git log --follow -p a.go", "git show HEAD~1:a.go",
		"git diff HEAD~2", "git blame a.go", "git ls-files", "git rev-parse HEAD", "git status",
		"git -C /repo ls-files", "git --no-pager log -n 3",
	} {
		if !runs(command) {
			t.Errorf("%q is refused; want it to run", command)
		}
	}
	for _, command := range []string{
		"touch evil.txt", "sed -i s/a/b/ a.go", "ls > evil.txt", "cat a.go `id`", "ls $(id)",
		"find . -exec touch x {} ;", "find . -fprint0 evil.txt", "find . -delete",
		"git diff --ext-diff", "git log --output=evil.txt", "git show --textconv a.go", "rg --pre cat x",
		"git grep -Otouch needle", "git -c core.pager=touch log", "git commit -m x", "git checkout a.go",
		"tail -f a.log", "tail -n 5 -F a.log", "tail --follow a.log", "tail --foll a.log",
		"tail '-f' a.log", "tail -\\f a.log", "tail -{f,n1} a.log", "tail \"--follow\" a.log",
		"sort -n a.txt", "sort --ou=out a.txt", "sort --compress-program=./x a.txt",
		"git -C /repo checkout a.go", "uniq a.txt out.txt", "sed -n 1p a.go", "file -C -m x", "rg --hostname-bin touch x",
		"rg -n needle", "find . -name x", "find . -name a.go '-delete'",
		"git log --'output'=a.go", "git log --out\"\"put=a.go", "git diff --ext\\-diff", "git log --o*",
		"git log --{output=a.go,}", "git -C 'x' log",
	} {
		if runs(command) {
			t.Errorf("%q runs; want it refused", command)
		}
	}
	// agy ends the turn at a command no rule matches; a denied one only fails.
	for _, command := range []string{
		"git ls-files *tests_fetcher*", "git log --format='%h'", "git grep needle", "git -C /repo grep needle",
		"git --no-pager grep needle", "find . -name x", "rg -n needle", "sort -n a.txt", "sed -n 1p a.go", "python3 x.py", "find",
	} {
		if !matches(deny, command) {
			t.Errorf("no deny rule matches %q, so it ends the turn", command)
		}
	}
}
