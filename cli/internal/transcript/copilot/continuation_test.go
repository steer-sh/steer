package copilot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/transcript"
)

// stepTexts renders each step as its kind and its text or target, each cut to
// its first line.
func stepTexts(steps []transcript.ContinuationStep) string {
	var out []string
	for _, s := range steps {
		text := s.Text
		if s.Kind == transcript.StepToolCall {
			text = s.Target
		}
		text, _, _ = strings.Cut(text, "\n")
		out = append(out, string(s.Kind)+":"+text)
	}
	return strings.Join(out, "|")
}

func writeSession(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// blockedSession is a Copilot session in which a hook denied call c1; a
// subagent's events, a skill's message and a person's message follow.
const blockedSession = `{"type":"user.message","id":"u1","timestamp":"t0","parentId":null,"data":{"content":"run it"}}
{"type":"assistant.message","id":"a1","timestamp":"t1","parentId":"u1","data":{"content":"","toolRequests":[{"toolCallId":"c1","name":"bash","arguments":{"command":"python x.py"}}]}}
{"type":"tool.execution_start","id":"s1","timestamp":"t2","parentId":"a1","data":{"toolCallId":"c1","toolName":"bash"}}
{"type":"tool.execution_complete","id":"r1","timestamp":"t3","parentId":"s1","data":{"toolCallId":"c1","success":false,"error":{"message":"Denied by preToolUse hook: use python3","code":"denied"}}}
{"type":"assistant.message","id":"x1","timestamp":"t4","parentId":"r1","agentId":"sub","data":{"content":"a subagent's words"}}
{"type":"user.message","id":"k1","timestamp":"t5","parentId":"x1","data":{"content":"skill text","source":"skill-pdf"}}
{"type":"assistant.message","id":"a2","timestamp":"t6","parentId":"k1","data":{"content":"","reasoningText":"python3 then","toolRequests":[{"toolCallId":"c2","name":"bash","arguments":{"command":"python3 x.py"}}]}}
{"type":"tool.execution_complete","id":"r2","timestamp":"t7","parentId":"a2","data":{"toolCallId":"c2","success":true,"result":{"content":"ok"}}}
{"type":"user.message","id":"u2","timestamp":"t8","parentId":"r2","data":{"content":"thanks"}}
{"type":"assistant.message","id":"a3","timestamp":"t9","parentId":"u2","data":{"content":"later"}}
`

// subagentSession is a session in which a hook denied a subagent's call c1; the
// main agent speaks, the subagent goes on, and a person starts another task.
const subagentSession = `{"type":"assistant.message","id":"a1","agentId":"sub","data":{"content":"","toolRequests":[{"toolCallId":"c1","name":"bash","arguments":{"command":"python x.py"}}]}}
{"type":"tool.execution_complete","id":"r1","agentId":"sub","data":{"toolCallId":"c1","success":false,"error":{"message":"Denied by preToolUse hook: use python3"}}}
{"type":"assistant.message","id":"m1","data":{"content":"the main agent waits"}}
{"type":"assistant.message","id":"a2","agentId":"sub","data":{"content":"retrying"}}
{"type":"user.message","id":"u2","data":{"content":"new task"}}
{"type":"assistant.message","id":"a3","agentId":"sub","data":{"content":"after"}}
`

// TestContinuationReadsFromTheDenial checks the reading from a denied call's
// completion: what it reads, whose events it skips, and where it stops.
func TestContinuationReadsFromTheDenial(t *testing.T) {
	recorded := func(name string) string { return filepath.Join("testdata", name) }
	cases := []struct {
		name, path, call string
		budget           transcript.ContinuationBudget
		steps, end       string
		called, denied   string
	}{
		{
			name: "to the person, past a subagent and a skill", path: writeSession(t, blockedSession), call: "c1",
			steps: "tool_result:Denied by preToolUse hook: use python3|thinking:python3 then|" +
				"tool_call:python3 x.py|tool_result:ok|human_turn:thanks",
			end: transcript.EndHumanTurn, called: "a1", denied: "r1",
		},
		{
			name: "a subagent's call, to the person's next task", path: writeSession(t, subagentSession), call: "c1",
			steps: "tool_result:Denied by preToolUse hook: use python3|assistant_text:retrying|human_turn:new task",
			end:   transcript.EndHumanTurn, called: "a1", denied: "r1",
		},
		{
			name: "a spent budget", path: writeSession(t, blockedSession), call: "c1",
			budget: transcript.ContinuationBudget{Steps: 2},
			steps:  "tool_result:Denied by preToolUse hook: use python3|thinking:python3 then",
			end:    transcript.EndBudget, called: "a1", denied: "r1",
		},
		{
			name: "a recorded global guard's shell denial", path: recorded("guard-bash.jsonl"),
			call: "call_i2PhrgqZle4JCIjB8sppyAEj",
			steps: "tool_result:Denied by preToolUse hook: delivery probe blocked this command|" +
				"assistant_text:The command was blocked by the delivery probe hook.",
			end:    transcript.EndTranscript,
			called: "f2701eb9-1c39-431e-bd4d-55547aa44bb5", denied: "710d7bc3-217f-46ba-943c-3af65de6af8a",
		},
		{
			name: "a recorded project guard's patch denial", path: recorded("guard-patch.jsonl"),
			call: "custom_call_023acfc180ae4891bdbc3dca26eacefa",
			steps: "tool_result:Denied by preToolUse hook: delivery probe blocked this command|" +
				"assistant_text:The edit was refused by the delivery-probe hook. I did not retry or run anything else.",
			end:    transcript.EndTranscript,
			called: "ef297874-7807-4f40-95c4-8ad12cc7cbc2", denied: "f2db8d4b-196c-407c-9ae3-5a968c7cc4e1",
		},
	}
	for _, tc := range cases {
		got, err := Continuation(tc.path, tc.call, tc.budget)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got.Granularity != transcript.JoinCall || got.EndReason != tc.end {
			t.Errorf("%s: %s ending %q (%s); want %s ending %q", tc.name,
				got.Granularity, got.EndReason, got.Reason, transcript.JoinCall, tc.end)
		}
		if s := stepTexts(got.Steps); s != tc.steps {
			t.Errorf("%s: steps\n got %s\nwant %s", tc.name, s, tc.steps)
		}
		if got.Anchors.BlockedCallEntry != tc.called || got.Anchors.DenialEntry != tc.denied {
			t.Errorf("%s: anchors %+v; want call %s, denial %s", tc.name, got.Anchors, tc.called, tc.denied)
		}
		if first := got.Steps[0]; first.Tool == "" || !first.IsError || first.ToolUseID != tc.call {
			t.Errorf("%s: the denial step = %+v; want the call's tool, id and error", tc.name, first)
		}
	}
}

// TestContinuationReadsARecordedCommitGateDenial follows a recorded commit-gate
// denial through the agent's reading, its ruling and the retried commit.
func TestContinuationReadsARecordedCommitGateDenial(t *testing.T) {
	got, err := Continuation(filepath.Join("testdata", "commit-deny.jsonl"),
		"call_f8df9b82345e4d3d8000e2d290a6cf4a", transcript.ContinuationBudget{})
	if err != nil {
		t.Fatal(err)
	}
	kinds := make([]string, len(got.Steps))
	for i, s := range got.Steps {
		kinds[i] = string(s.Kind)
	}
	want := "tool_result tool_call tool_result thinking assistant_text tool_call tool_result assistant_text"
	if strings.Join(kinds, " ") != want || got.EndReason != transcript.EndTranscript {
		t.Fatalf("steps %v ending %q; want %s", kinds, got.EndReason, want)
	}
	if got.Steps[1].Tool != "view" || !strings.HasSuffix(got.Steps[1].Target, "/adder.py") ||
		!strings.HasPrefix(got.Steps[4].Text, "REJECTED") ||
		!strings.Contains(got.Steps[5].Target, "git commit -m 'add adder'") {
		t.Errorf("steps = %+v", got.Steps)
	}
}

// TestContinuationSaysWhyItReachedNothing checks the reasons a reading gives
// when the row's call has no completion or no identifier.
func TestContinuationSaysWhyItReachedNothing(t *testing.T) {
	path := writeSession(t, blockedSession)
	for call, want := range map[string]string{"c9": "no result for call c9", "": "no call identifier"} {
		got, err := Continuation(path, call, transcript.ContinuationBudget{})
		if err != nil {
			t.Fatal(err)
		}
		if got.Reached() || !strings.Contains(got.Reason, want) {
			t.Errorf("call %q: %s (%s); want unavailable naming %q", call, got.Granularity, got.Reason, want)
		}
	}
}

// TestCallTargetNamesWhatACallActedOn covers each argument shape Copilot
// records: an object with a command or a path, and a bare patch.
func TestCallTargetNamesWhatACallActedOn(t *testing.T) {
	for raw, want := range map[string]string{
		`{"command":"ls","description":"list"}`: "ls",
		`{"path":"/r/a.py"}`:                    "/r/a.py",
		`"*** Begin Patch\n*** Update File: probe.txt\n@@\n-hello\n+x\n*** End Patch\n"`: "probe.txt",
		`"no patch here"`: "",
		`7`:               "",
	} {
		if got := callTarget([]byte(raw)); got != want {
			t.Errorf("callTarget(%s) = %q; want %q", raw, got, want)
		}
	}
}

// TestSessionTranscriptResolvesUnderCopilotsHome checks the path a session id
// names, and that an id that would leave the session directory names none.
func TestSessionTranscriptResolvesUnderCopilotsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COPILOT_HOME", home)
	got, err := SessionTranscript("s-1")
	if want := filepath.Join(home, "session-state", "s-1", "events.jsonl"); err != nil || got != want {
		t.Errorf("SessionTranscript = %q, %v; want %q", got, err, want)
	}
	for _, id := range []string{"", ".", "..", "../s-1", "a/b"} {
		if got, err := SessionTranscript(id); err == nil {
			t.Errorf("SessionTranscript(%q) = %q; want a refusal", id, got)
		}
	}
}
