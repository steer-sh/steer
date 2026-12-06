package copilot

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/transcript"
)

// TestStopBlockReadsARecordedCheckRepair reads a check block Copilot CLI
// recorded: the context is the turn that created hello.txt, and the continuation
// starts at the block, skips the reason Copilot delivered as a user message, and
// holds the repair.
func TestStopBlockReadsARecordedCheckRepair(t *testing.T) {
	path := filepath.Join("testdata", "stop-repair.jsonl")
	got, err := StopBlock(path, "steer check run: 88576bebceb31407", transcript.ContinuationBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Granularity != transcript.JoinEntry || got.Matches != 1 ||
		got.Anchors.DenialEntry != "ff6eeabd-f7d9-47ea-a19f-07d020805166" {
		t.Fatalf("reading = %+v", got.Continuation)
	}
	if s, want := stepTexts(got.Context), "human_turn:Create a file named hello.txt holding the word hi. "+
		"Do nothing else. Then stop. If a hook tells you something when you stop, do what it says.|"+
		"tool_call:printf 'hi' > hello.txt|tool_result:"; s != want {
		t.Errorf("context\n got %s\nwant %s", s, want)
	}
	if s, want := stepTexts(got.Steps), "hook_feedback:check.sh failed (exit 1) in /sandbox/work. "+
		"It is this repository's verification oracle, and its verdict applies to this turn's work.|"+
		"tool_call:printf 'ok' > stop-probe-ok.txt|tool_result:|"+
		"assistant_text:Created `stop-probe-ok.txt` containing `ok`."; s != want {
		t.Errorf("steps\n got %s\nwant %s", s, want)
	}
	if got.EndReason != transcript.EndTranscript {
		t.Errorf("end = %q", got.EndReason)
	}
}

// stopSession holds two blocks carrying one run line, a subagent's event, and
// a person's message after the second block's delivery.
const stopSession = `{"type":"user.message","id":"u1","timestamp":"t0","data":{"content":"make it"}}
{"type":"assistant.message","id":"a1","timestamp":"t1","data":{"content":"made"}}
{"type":"hook.end","id":"b1","timestamp":"t2","data":{"hookType":"agentStop","success":true,"output":{"decision":"block","reason":"failed\nsteer check run: r1"}}}
{"type":"user.message","id":"d1","timestamp":"t3","data":{"content":"failed\nsteer check run: r1","delivery":"queued"}}
{"type":"assistant.message","id":"x1","timestamp":"t4","agentId":"sub","data":{"content":"a subagent's words"}}
{"type":"assistant.message","id":"a2","timestamp":"t5","data":{"content":"repaired"}}
{"type":"hook.end","id":"b2","timestamp":"t6","data":{"hookType":"agentStop","success":true,"output":{"decision":"block","reason":"failed\nsteer check run: r1"}}}
{"type":"user.message","id":"d2","timestamp":"t7","data":{"content":"failed\nsteer check run: r1"}}
{"type":"user.message","id":"u2","timestamp":"t8","data":{"content":"stop"}}
{"type":"assistant.message","id":"a3","timestamp":"t9","data":{"content":"later"}}
`

// TestStopBlockStopsAtThePersonAndCountsRepeats checks that a later block in the
// reading is feedback rather than a person, that a person's message ends it, and
// that Matches counts every block carrying the line.
func TestStopBlockStopsAtThePersonAndCountsRepeats(t *testing.T) {
	cases := []struct {
		name    string
		budget  transcript.ContinuationBudget
		steps   string
		end     string
		context string
	}{
		{
			name:  "the whole reading",
			steps: "hook_feedback:failed|assistant_text:repaired|hook_feedback:failed",
			end:   transcript.EndHumanTurn, context: "human_turn:make it|assistant_text:made",
		},
		{
			name:   "a spent budget",
			budget: transcript.ContinuationBudget{Steps: 2, ContextSteps: -1},
			steps:  "hook_feedback:failed|assistant_text:repaired",
			end:    transcript.EndBudget,
		},
	}
	for _, tc := range cases {
		got, err := StopBlock(writeSession(t, stopSession), "steer check run: r1", tc.budget)
		if err != nil {
			t.Fatal(err)
		}
		if got.Anchors.DenialEntry != "b1" || got.Matches != 2 || got.EndReason != tc.end {
			t.Errorf("%s: anchored %q, %d matches, ending %q; want b1, 2, %q",
				tc.name, got.Anchors.DenialEntry, got.Matches, got.EndReason, tc.end)
		}
		if s := stepTexts(got.Steps); s != tc.steps {
			t.Errorf("%s: steps\n got %s\nwant %s", tc.name, s, tc.steps)
		}
		if s := stepTexts(got.Context); s != tc.context {
			t.Errorf("%s: context\n got %s\nwant %s", tc.name, s, tc.context)
		}
	}
}

// TestStopBlockSaysWhyItReachedNothing checks a line no block carries and a run
// that recorded none.
func TestStopBlockSaysWhyItReachedNothing(t *testing.T) {
	path := writeSession(t, stopSession)
	for line, want := range map[string]string{
		"steer check run: r9": "no agentStop block carrying",
		"":                    "no reason line",
	} {
		got, err := StopBlock(path, line, transcript.ContinuationBudget{})
		if err != nil {
			t.Fatal(err)
		}
		if got.Reached() || !strings.Contains(got.Reason, want) {
			t.Errorf("line %q: %s (%s); want unavailable naming %q", line, got.Granularity, got.Reason, want)
		}
	}
}
