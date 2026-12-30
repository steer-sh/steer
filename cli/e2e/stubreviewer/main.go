// Command stubreviewer stands in for a reviewer CLI in the end-to-end suite. Linked
// on PATH as agy, claude, codex or copilot, it takes that name as its provider, accepts only
// the argv the gate's adapter for that provider builds, and answers in that
// provider's reply format with the mode its script names for the call.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/steer-sh/steer-cli/e2e/stubreviewer/stubcall"
)

const (
	envScript = "STEER_STUB_SCRIPT" // one mode per call, the last one repeating; absent is clean
	envState  = "STEER_STUB_STATE"  // directory of per-call claim files
	envLog    = "STEER_STUB_LOG"    // JSON Lines file of Call records
	envSleep  = "STEER_STUB_SLEEP"  // seconds the sleep mode waits; default 30
)

// Call is the record the stub appends to the log.
type Call = stubcall.Call

var diffPathRe = regexp.MustCompile(`(?m)^\+\+\+ b/(\S+)`)

func main() {
	provider := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	call := Call{Provider: provider, Argv: os.Args[1:]}
	stdin, _ := io.ReadAll(os.Stdin)
	call.Stdin = string(stdin)
	if err := parseArgv(&call); err != nil {
		fmt.Fprintf(os.Stderr, "stub %s: %v\n", provider, err)
		os.Exit(64)
	}
	if provider == "codex" && !utf8.Valid(stdin) {
		fmt.Fprintln(os.Stderr, "Failed to read prompt from stdin: input is not valid UTF-8")
		os.Exit(1)
	}
	call.Cwd, _ = os.Getwd()
	call.Index = claim()
	call.Mode = mode(call.Index)
	record(call)
	os.Exit(reply(call))
}

// parseArgv accepts the argv shape of call.Provider's adapter and fills the prompt,
// model and effort it carries. Any other flag is an error.
func parseArgv(call *Call) error {
	args := call.Argv
	value := func(i int) (string, error) {
		if i+1 >= len(args) {
			return "", fmt.Errorf("flag %s needs a value", args[i])
		}
		return args[i+1], nil
	}
	switch call.Provider {
	case "agy":
		return parseAgyArgv(call, value)
	case "claude":
		seen := map[string]bool{}
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "-p", "--no-session-persistence", "--safe-mode", "--restricted":
				seen[args[i]] = true
			case "--output-format", "--tools", "--model", "--effort":
				v, err := value(i)
				if err != nil {
					return err
				}
				switch args[i] {
				case "--output-format":
					seen["json"] = v == "json"
				case "--tools":
					seen["read-only tools"] = v == "Read,Grep,Glob"
				case "--model":
					call.Model = v
				case "--effort":
					call.Effort = v
				}
				i++
			default:
				return fmt.Errorf("unknown flag %q", args[i])
			}
		}
		if !seen["-p"] || !seen["json"] || !seen["--no-session-persistence"] ||
			!seen["--safe-mode"] || !seen["read-only tools"] || !seen["--restricted"] {
			return fmt.Errorf("want -p --output-format json --no-session-persistence --safe-mode --tools Read,Grep,Glob --restricted, got %q", args)
		}
		call.Prompt = call.Stdin
	case "codex":
		if len(args) == 0 || args[0] != "exec" || args[len(args)-1] != "-" {
			return fmt.Errorf("want exec ... -, got %q", args)
		}
		seen := map[string]bool{}
		for i := 1; i < len(args)-1; i++ {
			switch args[i] {
			case "--json", "--skip-git-repo-check", "--ephemeral", "--ignore-user-config":
				seen[args[i]] = true
			case "--sandbox", "--disable", "--model", "-c":
				v, err := value(i)
				if err != nil {
					return err
				}
				if args[i] == "--sandbox" {
					seen["read-only"] = v == "read-only"
				} else if args[i] == "--disable" {
					if v != "hooks" && v != "apps" {
						return fmt.Errorf("unknown feature to disable %q", v)
					}
					seen[v+" off"] = true
				} else if args[i] == "--model" {
					call.Model = v
				} else if effort, ok := strings.CutPrefix(v, "model_reasoning_effort="); ok {
					call.Effort = effort
				} else {
					return fmt.Errorf("unknown config override %q", v)
				}
				i++
			default:
				return fmt.Errorf("unknown flag %q", args[i])
			}
		}
		if !seen["--json"] || !seen["--skip-git-repo-check"] || !seen["--ephemeral"] || !seen["--ignore-user-config"] ||
			!seen["read-only"] || !seen["hooks off"] || !seen["apps off"] {
			return fmt.Errorf("want --json --skip-git-repo-check --ephemeral --ignore-user-config --sandbox read-only --disable hooks --disable apps, got %q", args)
		}
		call.Prompt = call.Stdin
	case "copilot":
		return parseCopilotArgv(call, value)
	default:
		return fmt.Errorf("unknown provider name %q", call.Provider)
	}
	return nil
}

// parseAgyArgv accepts the agy adapter's argv: the steer-reviewer agent in
// accept-edits mode under the sandbox, stream-json both ways, and the prompt as one
// user message on stdin, under a private HOME that holds the agent and settings.
func parseAgyArgv(call *Call, value func(int) (string, error)) error {
	args := call.Argv
	want := map[string]string{"--agent": "steer-reviewer", "--mode": "accept-edits",
		"--input-format": "stream-json", "--output-format": "stream-json"}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--sandbox", "--disable-slash-commands":
			seen[args[i]] = true
			continue
		}
		v, err := value(i)
		if err != nil {
			return err
		}
		switch args[i] {
		case "--model":
			call.Model = v
		case "--effort":
			call.Effort = v
		case "--print-timeout":
			if _, err := time.ParseDuration(v); err != nil {
				return fmt.Errorf("--print-timeout %q: %v", v, err)
			}
		case "--agent", "--mode", "--input-format", "--output-format":
			if v != want[args[i]] {
				return fmt.Errorf("%s %q, want %q", args[i], v, want[args[i]])
			}
			seen[args[i]] = true
		default:
			return fmt.Errorf("unknown flag %q", args[i])
		}
		i++
	}
	for _, flag := range []string{"--sandbox", "--disable-slash-commands", "--agent", "--mode", "--input-format", "--output-format"} {
		if !seen[flag] {
			return fmt.Errorf("want %s, got %q", flag, args)
		}
	}
	var message struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(call.Stdin), &message); err != nil || message.Event != "user" || message.Message.Content == "" {
		return fmt.Errorf("want one stream-json user message on stdin: %v", err)
	}
	call.Prompt = message.Message.Content
	home := os.Getenv("HOME")
	for _, name := range []string{".gemini/antigravity-cli/settings.json", ".gemini/config/agents/steer-reviewer/agent.md"} {
		if _, err := os.Stat(filepath.Join(home, name)); err != nil {
			return fmt.Errorf("HOME %q lacks %s: %v", home, name, err)
		}
	}
	return nil
}

// copilotUsageFile is where a copilot call writes its usage, as --usage-output-file
// names it.
var copilotUsageFile string

// parseCopilotArgv accepts the copilot adapter's argv: the prompt as -p's argument,
// only the read tools, every permission kind but read denied, session sync off, and
// a usage file inside a private COPILOT_HOME that is not the operator's.
func parseCopilotArgv(call *Call, value func(int) (string, error)) error {
	args := call.Argv
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--no-custom-instructions", "--disable-builtin-mcps", "--no-ask-user", "--sync-session=off",
			"--available-tools=view,glob,grep",
			"--deny-tool=shell", "--deny-tool=write", "--deny-tool=memory", "--deny-tool=url":
			seen[args[i]] = true
		case "-p", "--output-format", "--usage-output-file", "--model", "--reasoning-effort":
			v, err := value(i)
			if err != nil {
				return err
			}
			switch args[i] {
			case "-p":
				call.Prompt = v
			case "--output-format":
				seen["json"] = v == "json"
			case "--usage-output-file":
				copilotUsageFile = v
			case "--model":
				call.Model = v
			case "--reasoning-effort":
				call.Effort = v
			}
			i++
		default:
			return fmt.Errorf("unknown flag %q", args[i])
		}
	}
	for _, flag := range []string{"json", "--no-custom-instructions", "--disable-builtin-mcps", "--no-ask-user",
		"--sync-session=off", "--available-tools=view,glob,grep", "--deny-tool=shell", "--deny-tool=write", "--deny-tool=memory", "--deny-tool=url"} {
		if !seen[flag] {
			return fmt.Errorf("want %s, got %q", flag, args)
		}
	}
	if call.Prompt == "" || call.Stdin != "" {
		return fmt.Errorf("want the prompt as -p's argument and nothing on stdin, got %q", args)
	}
	home := os.Getenv("COPILOT_HOME")
	if info, err := os.Stat(home); err != nil || !info.IsDir() {
		return fmt.Errorf("COPILOT_HOME %q is not a directory", home)
	}
	if filepath.Dir(copilotUsageFile) != home {
		return fmt.Errorf("usage file %q is outside COPILOT_HOME %q", copilotUsageFile, home)
	}
	return nil
}

// claim takes the lowest call index that no concurrent panel run holds.
func claim() int {
	dir := os.Getenv(envState)
	if dir == "" {
		return 0
	}
	for i := 0; ; i++ {
		f, err := os.OpenFile(filepath.Join(dir, "call-"+strconv.Itoa(i)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			f.Close()
			return i
		}
		if !os.IsExist(err) {
			return i
		}
	}
}

func mode(index int) string {
	data, err := os.ReadFile(os.Getenv(envScript))
	if err != nil {
		return "clean"
	}
	var modes []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			modes = append(modes, line)
		}
	}
	if len(modes) == 0 {
		return "clean"
	}
	return modes[min(index, len(modes)-1)]
}

func record(call Call) {
	path := os.Getenv(envLog)
	if path == "" {
		return
	}
	line, _ := json.Marshal(call)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(line, '\n'))
}

func finding(n int, file string) string {
	return findingAt("BLOCKING", n, file)
}

func findingAt(severity string, n int, file string) string {
	return fmt.Sprintf("[%d] SEVERITY: %s\n    FILE: %s\n    CLAIM: stub finding %d.\n    FAILS WHEN: the stub says so.\n", n, severity, file, n)
}

// reply writes the answer for call.Mode and returns the exit code.
func reply(call Call) int {
	file := "stats.py"
	if m := diffPathRe.FindStringSubmatch(call.Prompt); m != nil {
		file = m[1]
	}
	var text string
	switch call.Mode {
	case "clean":
		text = "NO FINDINGS"
	case "finding":
		text = finding(1, file)
	case "findings":
		text = finding(1, file) + finding(2, file) + finding(3, file)
	case "withdrawn":
		text = "The stub checked it.\n\nDECISION: withdrawn"
	case "stands":
		text = "The stub checked it.\n\nDECISION: stands"
	case "nitpick":
		text = findingAt("NITPICK", 1, file)
	case "malformed":
		if call.Provider == "codex" {
			codexReply("I read the change and have some thoughts but no structured answer.")
		} else {
			fmt.Print("{not json")
		}
		return 0
	case "empty":
		return 0
	case "exit":
		fmt.Fprintln(os.Stderr, "stub: the reviewer crashed")
		return 3
	case "auth":
		fmt.Fprintln(os.Stderr, "stub: authentication required, not signed in")
		return 1
	case "unknown-model":
		fmt.Fprintf(os.Stderr, "stub: unknown model %q\n", call.Model)
		return 1
	case "sleep":
		seconds, err := strconv.Atoi(os.Getenv(envSleep))
		if err != nil {
			seconds = 30
		}
		time.Sleep(time.Duration(seconds) * time.Second)
		text = "NO FINDINGS"
	default:
		fmt.Fprintf(os.Stderr, "stub: unknown mode %q\n", call.Mode)
		return 65
	}
	switch call.Provider {
	case "agy":
		for _, event := range []any{
			map[string]any{"event": "init", "init": map[string]any{"model": "stub-model", "agent": "steer-reviewer"}},
			map[string]any{"event": "result", "result": map[string]any{"response": text, "status": "SUCCESS",
				"usage": map[string]int{"input_tokens": 1200, "output_tokens": 30, "thinking_tokens": 0,
					"cache_read_tokens": 0, "total_tokens": 1230}}},
		} {
			line, _ := json.Marshal(event)
			fmt.Println(string(line))
		}
	case "claude":
		out, _ := json.Marshal(map[string]any{"result": text, "is_error": false, "subtype": "success",
			"total_cost_usd": 0.01, "usage": map[string]any{"input_tokens": 2, "cache_creation_input_tokens": 600,
				"cache_read_input_tokens": 600, "output_tokens": 30, "output_tokens_details": map[string]int{"thinking_tokens": 0}}})
		fmt.Println(string(out))
	case "copilot":
		copilotReply(text)
	default:
		codexReply(text)
	}
	return 0
}

// copilotReply prints text as `copilot --output-format json` does: a tool turn with no
// content, then the answer, then the result. The usage goes to the usage file.
func copilotReply(text string) {
	for _, event := range []any{
		map[string]any{"type": "session.start", "data": map[string]any{"copilotVersion": "stub"}},
		map[string]any{"type": "assistant.message", "data": map[string]any{"content": "", "model": "stub-model",
			"toolRequests": []any{map[string]any{"name": "view"}}}},
		map[string]any{"type": "assistant.message", "data": map[string]any{"content": text, "model": "stub-model",
			"phase": "final_answer", "toolRequests": []any{}}},
		map[string]any{"type": "result", "exitCode": 0, "usage": map[string]any{"premiumRequests": 1}},
	} {
		line, _ := json.Marshal(event)
		fmt.Println(string(line))
	}
	usage, _ := json.Marshal(map[string]any{"modelMetrics": map[string]any{"stub-model": map[string]any{
		"usage": map[string]int{"inputTokens": 1200, "outputTokens": 30, "cacheReadTokens": 600,
			"cacheWriteTokens": 0, "reasoningTokens": 0}}}})
	os.WriteFile(copilotUsageFile, usage, 0o600)
}

// codexReply prints text as `codex exec --json` does: the agent message between the
// turn's events, with the usage on turn.completed.
func codexReply(text string) {
	for _, event := range []any{
		map[string]any{"type": "thread.started", "thread_id": "stub-thread"},
		map[string]any{"type": "turn.started"},
		map[string]any{"type": "item.completed", "item": map[string]any{"id": "item_0", "type": "agent_message", "text": text}},
		map[string]any{"type": "turn.completed", "usage": map[string]int{"input_tokens": 1200,
			"cached_input_tokens": 600, "cache_write_input_tokens": 0, "output_tokens": 30, "reasoning_output_tokens": 0}},
	} {
		line, _ := json.Marshal(event)
		fmt.Println(string(line))
	}
}
