package firingaudit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/steer-sh/steer-cli/internal/adjudication"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/transcript"
)

func TestReachReportsWhatTheRowsLocatorsAllow(t *testing.T) {
	row := ccRow(t, "a", "2026-09-20T01:00:00Z")
	if got := row.Reach(); got.Granularity != transcript.JoinCall {
		t.Errorf("a Claude Code row with both locators = %q (%s); want %q",
			got.Granularity, got.Reason, transcript.JoinCall)
	}

	gone := ccRow(t, "b", "2026-09-20T01:00:00Z")
	absent := filepath.Join(t.TempDir(), "absent.jsonl")
	gone.Locators["transcript_path"] = absent
	got := gone.Reach()
	if got.Granularity != transcript.JoinUnavailable || !strings.Contains(got.Reason, "gone") {
		t.Errorf("a missing transcript = %q (%s); want unavailable naming it",
			got.Granularity, got.Reason)
	}
	if got.TranscriptPath != absent || got.CallID != "toolu_b" {
		t.Errorf("reach = %+v; want the locators it looked at kept", got)
	}

	bare := ccRow(t, "c", "2026-09-20T01:00:00Z")
	bare.Locators = nil
	if got := bare.Reach(); got.Granularity != transcript.JoinUnavailable {
		t.Errorf("a row without locators = %q; want unavailable", got.Granularity)
	}

	// A Copilot CLI row names no transcript: its session id finds the file
	// under Copilot's home, and a row without one reaches nothing.
	copilotRow := copilotRowFor(t, "d")
	if got := copilotRow.Reach(); got.Granularity != transcript.JoinCall || got.CallID != "call_d" ||
		filepath.Base(filepath.Dir(got.TranscriptPath)) != "sess_d" {
		t.Errorf("a Copilot row = %+v; want %q at call_d in session sess_d", got, transcript.JoinCall)
	}
	noSession := copilotRowFor(t, "i")
	delete(noSession.Locators, "session_id")
	if got := noSession.Reach(); got.Granularity != transcript.JoinUnavailable ||
		!strings.Contains(got.Reason, "session id") {
		t.Errorf("a Copilot row without its session = %q (%s); want unavailable naming it",
			got.Granularity, got.Reason)
	}
	escape := copilotRowFor(t, "j")
	escape.Locators["session_id"] = "../sess_j"
	if got := escape.Reach(); got.Granularity != transcript.JoinUnavailable ||
		!strings.Contains(got.Reason, "names no Copilot session directory") {
		t.Errorf("a Copilot session id outside its directory = %q (%s); want unavailable",
			got.Granularity, got.Reason)
	}

	// A Codex row reaches its turn. Its call identifier stays off the reach:
	// a blocked call has no rollout entry, so nothing would read it.
	codex := codexRow(t, "d", "2026-09-20T01:00:00Z")
	reach := codex.Reach()
	if reach.Granularity != transcript.JoinTurn {
		t.Errorf("a Codex row = %q (%s); want %q",
			reach.Granularity, reach.Reason, transcript.JoinTurn)
	}
	if reach.TurnID != "turn_d" || reach.CallID != "" {
		t.Errorf("reach = %+v; want the turn named and no call claimed", reach)
	}

	noTurn := codexRow(t, "e", "2026-09-20T01:00:00Z")
	delete(noTurn.Locators, "turn_id")
	if got := noTurn.Reach(); got.Granularity != transcript.JoinUnavailable ||
		!strings.Contains(got.Reason, "turn identifier") {
		t.Errorf("a Codex row without its turn = %q (%s); want unavailable naming it",
			got.Granularity, got.Reason)
	}

	// A Pi row reaches the call through tool_call_id; Claude Code's key
	// does not stand in for it.
	pi := piRow(t, "f", "2026-09-20T01:00:00Z")
	if got := pi.Reach(); got.Granularity != transcript.JoinCall || got.CallID != "call_f" {
		t.Errorf("a Pi row = %+v; want %q at call_f", got, transcript.JoinCall)
	}
	// A call another tool made has no entry, so it is not queued as readable.
	nested := piRow(t, "h", "2026-09-20T01:00:00Z")
	nested.Locators["tool_call_id"] = "call_h/1"
	if got := nested.Reach(); got.Granularity != transcript.JoinUnavailable ||
		!strings.Contains(got.Reason, "inside call call_h") {
		t.Errorf("a nested Pi call = %q (%s); want unavailable naming its parent",
			got.Granularity, got.Reason)
	}
	ccKey := piRow(t, "g", "2026-09-20T01:00:00Z")
	ccKey.Locators["tool_use_id"] = ccKey.Locators["tool_call_id"]
	delete(ccKey.Locators, "tool_call_id")
	if got := ccKey.Reach(); got.Granularity != transcript.JoinUnavailable ||
		!strings.Contains(got.Reason, "call identifier") {
		t.Errorf("a Pi row without tool_call_id = %q (%s); want unavailable naming it",
			got.Granularity, got.Reason)
	}
}

// copilotRowFor builds a Copilot row as a PreToolUse hook records it, with the
// session's events.jsonl, holding the denied call and the reply after it, under
// a Copilot home of its own.
func copilotRowFor(t *testing.T, id string) Row {
	t.Helper()
	home := t.TempDir()
	t.Setenv("COPILOT_HOME", home)
	call, session := "call_"+id, "sess_"+id
	dir := filepath.Join(home, "session-state", session)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"user.message","id":"u1","data":{"content":"run x"}}
{"type":"assistant.message","id":"a1","data":{"content":"","toolRequests":[{"toolCallId":"` + call + `","name":"bash","arguments":{"command":"python x.py"}}]}}
{"type":"tool.execution_complete","id":"r1","data":{"toolCallId":"` + call + `","success":false,"error":{"message":"Denied by preToolUse hook: blocked"}}}
{"type":"assistant.message","id":"a2","data":{"content":"I will use python3."}}
`
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return Row{
		FiringID: id, HookName: "guard", Harness: "copilot", Timestamp: "2026-09-20T01:00:00Z",
		HookDigest: "hook1", RuleHash: "rule1",
		Locators: map[string]string{"tool_use_id": call, "session_id": session, "cwd": "/r"},
	}
}

// A Copilot task subagent's PreToolUse hook sends the subagent's agentId as the
// session id, while its events sit in the root session's file: the recorded
// subagent fixture's call reaches that file, and an id no file carries does not.
func TestACopilotSubagentRowReachesItsRootSessionFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COPILOT_HOME", home)
	fixture, err := os.ReadFile(filepath.Join("..", "transcript", "copilot", "testdata", "subagent-bash.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	rootFile := filepath.Join(home, "session-state", "d1d68c11-02f9-4bf0-bfa6-b5bc9d225965", "events.jsonl")
	other := filepath.Join(home, "session-state", "other", "events.jsonl")
	for path, body := range map[string][]byte{rootFile: fixture, other: []byte(`{"type":"user.message","id":"u1","data":{"content":"hi"}}` + "\n")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	row := func(session string) Row {
		return Row{FiringID: "s", HookName: "guard", Harness: "copilot", Timestamp: "2026-12-06T19:56:10Z",
			Locators: map[string]string{"tool_use_id": "call_Ia8BfjohFVW64ivv5sdu8Hyx", "session_id": session}}
	}
	if got := row("f3a693d9-6e91-40fa-a663-a1ef06f89146").Reach(); got.Granularity != transcript.JoinCall ||
		got.TranscriptPath != rootFile {
		t.Errorf("a subagent row reached %q at %q (%s); want %q at the root file",
			got.Granularity, got.TranscriptPath, got.Reason, transcript.JoinCall)
	}
	if got := row("no-such-agent").Reach(); got.Granularity != transcript.JoinUnavailable ||
		!strings.Contains(got.Reason, "is gone") {
		t.Errorf("an id no file carries reached %q (%s); want unavailable", got.Granularity, got.Reason)
	}
	// A session restored after the first lookup keeps an mtime older than that lookup.
	restored := filepath.Join(home, "session-state", "restored", "events.jsonl")
	later := `{"type":"tool.execution_complete","id":"c9","agentId":"late-agent","data":{"toolCallId":"call_Ia8BfjohFVW64ivv5sdu8Hyx","success":false}}` + "\n"
	if err := os.MkdirAll(filepath.Dir(restored), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(restored, []byte(later), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(restored, old, old); err != nil {
		t.Fatal(err)
	}
	if got := row("late-agent").Reach(); got.TranscriptPath != restored {
		t.Errorf("a subagent in a session restored after the first lookup reached %q (%s); want %q",
			got.TranscriptPath, got.Reason, restored)
	}
	if os.Geteuid() == 0 {
		return // root stats through any permission
	}
	locked := filepath.Dir(restored)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if got := row("no-such-agent").Reach(); got.Granularity != transcript.JoinUnavailable ||
		!strings.Contains(got.Reason, "permission denied") {
		t.Errorf("a lookup past a session it cannot stat reached %q (%s); want the access error",
			got.Granularity, got.Reason)
	}
}

// piRow builds a Pi row whose session holds the blocked call and its denial.
func piRow(t *testing.T, id, timestamp string) Row {
	t.Helper()
	call := "call_" + id
	path := filepath.Join(t.TempDir(), "session.jsonl")
	body := `{"type":"session","version":3,"id":"s","cwd":"/r"}
{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"run x"}}
{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","content":[{"type":"toolCall","id":"` + call + `","name":"bash","arguments":{"command":"python x.py"}}]}}
{"type":"message","id":"r1","parentId":"a1","message":{"role":"toolResult","toolCallId":"` + call + `","toolName":"bash","content":[{"type":"text","text":"blocked"}],"isError":true}}
{"type":"message","id":"a2","parentId":"r1","message":{"role":"assistant","content":[{"type":"text","text":"I will use python3."}]}}
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return Row{
		FiringID:   id,
		HookName:   "guard",
		Harness:    "pi",
		Timestamp:  timestamp,
		HookDigest: "hook1",
		RuleHash:   "rule1",
		Locators:   map[string]string{"tool_call_id": call, "transcript_path": path},
	}
}

func TestContinuationDispatchesToTheHarnessThatRecordedTheRow(t *testing.T) {
	got, err := codexRow(t, "a", "2026-09-20T01:00:00Z").
		Continuation(transcript.ContinuationBudget{})
	if err != nil {
		t.Fatalf("the Codex reading failed: %v", err)
	}
	if got.Granularity != transcript.JoinTurn || len(got.Steps) != 2 {
		t.Fatalf("a Codex row read as %q with %d steps; want %q with 2",
			got.Granularity, len(got.Steps), transcript.JoinTurn)
	}
	if got.Harness != harness.Codex {
		t.Errorf("the reading named harness %q; want %q", got.Harness, harness.Codex)
	}

	cc, err := ccRow(t, "b", "2026-09-20T01:00:00Z").
		Continuation(transcript.ContinuationBudget{})
	if err != nil {
		t.Fatalf("the Claude Code reading failed: %v", err)
	}
	if cc.Granularity != transcript.JoinCall {
		t.Errorf("a Claude Code row read as %q; want %q",
			cc.Granularity, transcript.JoinCall)
	}

	pi, err := piRow(t, "c", "2026-09-20T01:00:00Z").
		Continuation(transcript.ContinuationBudget{})
	if err != nil {
		t.Fatalf("the Pi reading failed: %v", err)
	}
	if pi.Granularity != transcript.JoinCall || pi.Harness != harness.Pi ||
		pi.Anchors.DenialEntry != "r1" || len(pi.Steps) != 2 {
		t.Errorf("a Pi row read as %+v; want the denial r1 and the step after it", pi)
	}

	copilot, err := copilotRowFor(t, "d").Continuation(transcript.ContinuationBudget{})
	if err != nil {
		t.Fatalf("the Copilot reading failed: %v", err)
	}
	if copilot.Granularity != transcript.JoinCall || copilot.Harness != harness.Copilot ||
		copilot.Anchors.DenialEntry != "r1" || len(copilot.Steps) != 2 {
		t.Errorf("a Copilot row read as %+v; want the denial r1 and the step after it", copilot)
	}
}

func TestRecordStampsTheTurnGranularityItReached(t *testing.T) {
	row := codexRow(t, "a", "2026-09-20T01:00:00Z")
	dir := t.TempDir()

	receipt, err := Record([]Row{row}, dir, Judgment{
		FiringID:              "a",
		Judgment:              adjudication.Prevented,
		Rationale:             "the command used bare python",
		ContinuationInspected: true,
		ContinuationOutcome:   "the task continued with python3",
	}, transcript.ContinuationBudget{})
	if err != nil {
		t.Fatalf("the judgment failed: %v", err)
	}
	// The turn is what was read, and the receipt says so rather than naming
	// the harness: a reader of the receipt needs the attribution limit, not
	// the harness's name.
	if receipt.Join != transcript.JoinTurn {
		t.Errorf("join = %q; want %q", receipt.Join, transcript.JoinTurn)
	}
	if receipt.JoinSteps != 2 {
		t.Errorf("join steps = %d; want the 2 read", receipt.JoinSteps)
	}
	if receipt.JoinAnchors == nil || receipt.JoinAnchors.TurnID != "turn_a" {
		t.Errorf("anchors = %+v; want the turn that was opened", receipt.JoinAnchors)
	}
	if receipt.JoinAnchors.DenialEntry != "" {
		t.Errorf("anchors = %+v; want no entry claimed for a call Codex never recorded",
			receipt.JoinAnchors)
	}
}

func TestRecordKeepsTheJudgmentWhenTheTranscriptWillNotOpen(t *testing.T) {
	// The path passes the existence test and then fails to read, which is a
	// limit on the continuation and not on the reading of the action.
	row := ccRow(t, "a", "2026-09-20T01:00:00Z")
	row.Locators["transcript_path"] = t.TempDir()
	dir := t.TempDir()

	receipt, err := Record([]Row{row}, dir, Judgment{
		FiringID:  "a",
		Judgment:  adjudication.Incorrect,
		Rationale: "the command was ordinary work",
	}, transcript.ContinuationBudget{})
	if err != nil {
		t.Fatalf("an unreadable transcript stopped the judgment: %v", err)
	}
	if receipt.Join != transcript.JoinUnavailable || receipt.JoinSteps != 0 {
		t.Errorf("join = %q at %d steps; want %q at 0",
			receipt.Join, receipt.JoinSteps, transcript.JoinUnavailable)
	}

	if _, err := Record([]Row{row}, dir, Judgment{
		FiringID:              "a",
		Judgment:              adjudication.Incorrect,
		ContinuationInspected: true,
	}, transcript.ContinuationBudget{}); err == nil {
		t.Error("a claim to have read the unreadable transcript was accepted")
	}

	c, err := Show([]Row{row}, "a", nil, transcript.ContinuationBudget{})
	if err != nil {
		t.Fatalf("an unreadable transcript stopped the case: %v", err)
	}
	if c.Continuation.Granularity != transcript.JoinUnavailable {
		t.Errorf("shown join = %q; want %q",
			c.Continuation.Granularity, transcript.JoinUnavailable)
	}
}

func TestRecordStampsTheImplementationAndTheJoinItself(t *testing.T) {
	row := ccRow(t, "a", "2026-09-20T01:00:00Z")
	row.MasterBuildDigest = "build1"
	dir := t.TempDir()

	receipt, err := Record([]Row{row}, dir, Judgment{
		FiringID:              "a",
		Judgment:              adjudication.Prevented,
		Rationale:             "the script would have raised",
		ContinuationInspected: true,
		ContinuationOutcome:   "the task carried on with python3",
		Selection:             "oldest unread",
	}, transcript.ContinuationBudget{})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.HookDigest != "hook1" || receipt.RuleHash != "rule1" ||
		receipt.MasterBuildDigest != "build1" {
		t.Errorf("receipt stamps = %+v; want the row's own", receipt)
	}
	if receipt.HookID != "guard" || receipt.Harness != "claude-code" {
		t.Errorf("receipt identity = %+v; want the row's hook and harness", receipt)
	}
	if receipt.Join != transcript.JoinCall || receipt.JoinSteps != 2 {
		t.Errorf("join = %q at %d steps; want %q at 2",
			receipt.Join, receipt.JoinSteps, transcript.JoinCall)
	}
	if receipt.JoinAnchors == nil || receipt.JoinAnchors.DenialEntry != "denial" {
		t.Errorf("anchors = %+v; want the denial entry the walk read", receipt.JoinAnchors)
	}
	if receipt.JudgedAt == "" {
		t.Error("the receipt carries no time")
	}

	stored, err := adjudication.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].FiringID != "a" {
		t.Errorf("stored = %+v; want the one receipt", stored)
	}
}

func TestRecordRefusesAJudgmentItCannotStandBehind(t *testing.T) {
	gone := ccRow(t, "a", "2026-09-20T01:00:00Z")
	gone.Locators["transcript_path"] = filepath.Join(t.TempDir(), "absent.jsonl")
	dir := t.TempDir()

	_, err := Record([]Row{gone}, dir, Judgment{
		FiringID:              "a",
		Judgment:              adjudication.Prevented,
		ContinuationInspected: true,
	}, transcript.ContinuationBudget{})
	if err == nil {
		t.Error("a claim to have read an unreachable continuation was accepted")
	}

	// The same firing judged without that claim is ordinary work.
	receipt, err := Record([]Row{gone}, dir, Judgment{
		FiringID: "a",
		Judgment: adjudication.Prevented,
	}, transcript.ContinuationBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Join != transcript.JoinUnavailable {
		t.Errorf("join = %q; want %q", receipt.Join, transcript.JoinUnavailable)
	}

	if _, err := Record([]Row{gone}, dir, Judgment{
		FiringID: "nothing",
		Judgment: adjudication.Prevented,
	}, transcript.ContinuationBudget{}); err == nil {
		t.Error("a judgment of a firing no row carries was accepted")
	}
}

func TestShowGathersTheActionTheContinuationAndThePriorReadings(t *testing.T) {
	row := ccRow(t, "a", "2026-09-20T01:00:00Z")
	row.Evidence = []byte(`{"tool_input":{"command":"python x.py"}}`)
	receipts := []adjudication.Receipt{
		{Subject: adjudication.SubjectGuard, FiringID: "other", Judgment: adjudication.Prevented},
		{Subject: adjudication.SubjectGuard, FiringID: "a", Judgment: adjudication.Unresolved},
	}

	c, err := Show([]Row{row}, "a", receipts, transcript.ContinuationBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Evidence.Source != Inline {
		t.Errorf("evidence = %q; want the inline bundle", c.Evidence.Source)
	}
	if c.Continuation.Granularity != transcript.JoinCall || len(c.Continuation.Steps) != 2 {
		t.Errorf("continuation = %q at %d steps; want %q at 2",
			c.Continuation.Granularity, len(c.Continuation.Steps), transcript.JoinCall)
	}
	if len(c.Prior) != 1 || c.Prior[0].Judgment != adjudication.Unresolved {
		t.Errorf("prior = %+v; want only this firing's judgment", c.Prior)
	}

	// The blocked action is what a reader judges, so it must survive the
	// serialization a caller hands to the reader.
	encoded, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"command":"python x.py"`) {
		t.Errorf("encoded case dropped the blocked action: %s", encoded)
	}

	if _, err := Show([]Row{row}, "nothing", nil,
		transcript.ContinuationBudget{}); err == nil {
		t.Error("an identifier no row carries returned a case")
	}
}

func TestRecordKeepsWhatWasReadApartFromWhatTheLookupReached(t *testing.T) {
	row := ccRow(t, "a", "2026-09-20T01:00:00Z")
	dir := t.TempDir()

	// The reading saw one of the two steps, because a byte allowance withheld
	// the other. The receipt says both numbers.
	receipt, err := Record([]Row{row}, dir, Judgment{
		FiringID:              "a",
		Judgment:              adjudication.Prevented,
		ContinuationInspected: true,
		InspectedSteps:        1,
	}, transcript.ContinuationBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.JoinSteps != 2 || receipt.InspectedSteps != 1 {
		t.Errorf("join_steps=%d inspected_steps=%d; want 2 reached and 1 read",
			receipt.JoinSteps, receipt.InspectedSteps)
	}

	// An extent above what the lookup reached is a claim about evidence that
	// was never there.
	if _, err := Record([]Row{row}, dir, Judgment{
		FiringID:              "a",
		Judgment:              adjudication.Prevented,
		ContinuationInspected: true,
		InspectedSteps:        3,
	}, transcript.ContinuationBudget{}); err == nil {
		t.Error("an extent beyond the lookup's reach was accepted")
	}

	// An extent without the inspection it describes is the same false record.
	if _, err := Record([]Row{row}, dir, Judgment{
		FiringID:       "a",
		Judgment:       adjudication.Prevented,
		InspectedSteps: 1,
	}, transcript.ContinuationBudget{}); err == nil {
		t.Error("read steps were accepted beside an uninspected continuation")
	}
}

// Neither recorder can put a negative extent in the stream.
func TestRecordersRefuseANegativeInspectedExtent(t *testing.T) {
	dir := t.TempDir()
	row := ccRow(t, "a", "2026-09-20T01:00:00Z")
	if _, err := Record([]Row{row}, dir, Judgment{
		FiringID: "a", Judgment: adjudication.Prevented, InspectedSteps: -1,
	}, transcript.ContinuationBudget{}); err == nil {
		t.Error("Record accepted a negative extent")
	}
	if _, err := RecordCheck([]CheckCase{mixedCase(t)}, dir, CheckJudgment{
		RunID: "1a", InspectedSteps: -1,
		Failures: []adjudication.Failure{{Kind: adjudication.FailureCheck, Check: "go",
			Validity: adjudication.Valid, Attribution: adjudication.Introduced}},
	}, transcript.ContinuationBudget{}); err == nil {
		t.Error("RecordCheck accepted a negative extent")
	}
	if stored, _ := adjudication.Load(dir); len(stored) != 0 {
		t.Errorf("the stream holds %+v", stored)
	}
}

// subagentRow is a Claude Code row recorded inside subagent agent: its
// transcript path names the session file, which holds no result for the call.
func subagentRow(t *testing.T, agent string) (Row, string) {
	t.Helper()
	row := ccRow(t, "s", "2026-09-20T01:00:00Z")
	session := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(session, []byte(`{"uuid":"spawn","parentUuid":"","type":"assistant","message":{"content":[{"type":"text","text":"starting an agent"}]}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	row.Locators["transcript_path"] = session
	row.Locators["agent_id"] = agent
	return row, session
}

func TestContinuationReadsASubagentsOwnTranscript(t *testing.T) {
	row, session := subagentRow(t, "a1")
	agentFile := filepath.Join(strings.TrimSuffix(session, ".jsonl"), "subagents", "agent-a1.jsonl")
	if err := os.MkdirAll(filepath.Dir(agentFile), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.ReadFile(transcriptFor(t, "toolu_s"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(root)), "\n") {
		lines = append(lines, strings.Replace(line, "{", `{"isSidechain":true,"agentId":"a1",`, 1))
	}
	if err := os.WriteFile(agentFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if reach := row.Reach(); reach.Granularity != transcript.JoinCall || reach.TranscriptPath != agentFile {
		t.Errorf("reach = %+v; want the call joined in the agent's file", reach)
	}
	got, err := row.Continuation(transcript.ContinuationBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Granularity != transcript.JoinCall || len(got.Steps) != 2 {
		t.Fatalf("continuation = %+v; want the denial and the step after it", got)
	}
	if got.Anchors.TranscriptPath != agentFile || got.Anchors.DenialEntry != "denial" {
		t.Errorf("anchors = %+v; want the agent file read named", got.Anchors)
	}
}

func TestContinuationSaysASubagentsTranscriptIsAbsent(t *testing.T) {
	row, session := subagentRow(t, "a1")
	got, err := row.Continuation(transcript.ContinuationBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Reached() || got.Anchors.TranscriptPath != session {
		t.Errorf("continuation = %+v; want the session file read and nothing reached", got)
	}
	if !strings.Contains(got.Reason, "agent-a1.jsonl is absent") {
		t.Errorf("reason = %q; want it to name the absent agent file", got.Reason)
	}
}

func TestReachRefusesAnUnreadableSubagentTranscript(t *testing.T) {
	row, session := subagentRow(t, "a1")
	// A file where the directory belongs makes the agent path unstattable
	// without being absent.
	if err := os.WriteFile(strings.TrimSuffix(session, ".jsonl"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got := row.Reach()
	if got.Granularity != transcript.JoinUnavailable || !strings.Contains(got.Reason, "cannot be read") ||
		got.AgentID != "a1" {
		t.Errorf("reach = %+v; want unavailable naming the unreadable agent file", got)
	}
}
