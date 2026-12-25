package gate

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Decision-flow cases: the chain, the cap, the cleared record, and the ledger rows each
// branch writes. Driven through a stub reviewer, because the branch structure is what
// is under test and a real panel would make it a model test instead.

// stubReviewer answers from a script, one entry per call, repeating the last.
// The panel calls it concurrently, so mu guards the script position.
type stubReviewer struct {
	replies []RawRun
	calls   int
	// prompts holds every prompt the stub was handed, in call order.
	prompts []string
	mu      sync.Mutex
}

func (s *stubReviewer) Name() string       { return "stub" }
func (s *stubReviewer) ModelLabel() string { return "stub-model" }

func (s *stubReviewer) Review(_ context.Context, prompt, _ string) RawRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prompts = append(s.prompts, prompt)
	reply := s.replies[min(s.calls, len(s.replies)-1)]
	s.calls++
	return reply
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func findingReply(text string) RawRun {
	return RawRun{Response: text, Status: "SUCCESS"}
}

const oneFinding = "[1] SEVERITY: BLOCKING\n    FILE: a.py\n    CLAIM: x.\n    FAILS WHEN: y.\n"

// harness wires an engine over a temp state dir and a real repo.
type harness struct {
	t        *testing.T
	cfg      Config
	repo     string
	reviewer *stubReviewer
	// spec is the tree the gate reads, which the real adapter takes from the shape of
	// the command. Varying it between rounds is what a dropped staging step looks like.
	spec DiffSpec
	// turnKey and turnID are the turn identity the adapter would pass.
	turnKey, turnID string
	// message is the commit message; empty means "subject".
	message string
	// commitDir is the directory a held review's commit runs in; empty means repo.
	commitDir string
}

func newHarness(t *testing.T, replies ...RawRun) *harness {
	t.Helper()
	cfg := Defaults()
	cfg.StateDir = t.TempDir()
	cfg.ReviewerRuns = 2
	repo := buildRepo(t, map[string]string{"a.py": lines(120)})
	return &harness{t: t, cfg: cfg, repo: repo, reviewer: &stubReviewer{replies: replies},
		spec: DiffSpec{StagedOnly: true}}
}

func (h *harness) handle() Decision {
	h.t.Helper()
	return h.handleWith(h.reviewer)
}

// handleWith is handle with another reviewer in place of the harness's stub.
func (h *harness) handleWith(reviewer Reviewer) Decision {
	h.t.Helper()
	engine := NewEngine(h.cfg, reviewer)
	return engine.Handle(context.Background(), Request{
		Repo:      h.repo,
		Actor:     "session-1",
		Channel:   ChannelPreToolUse,
		SessionID: "session-1",
		Spec:      h.spec,
		Message:   cmp.Or(h.message, "subject"),
		TurnKey:   h.turnKey,
		TurnID:    h.turnID,
	})
}

// rows reads back every adjudication row written so far.
func (h *harness) rows() []map[string]any {
	h.t.Helper()
	raw, err := os.ReadFile(h.cfg.LogFile())
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			h.t.Fatalf("unreadable row %q: %v", line, err)
		}
		out = append(out, row)
	}
	return out
}

// lastRow is the last row written other than a release row.
func (h *harness) lastRow() map[string]any {
	rows := h.reviewRows()
	if len(rows) == 0 {
		h.t.Fatal("no adjudication row was written")
	}
	return rows[len(rows)-1]
}

// reviewRows is every row except the release rows.
func (h *harness) reviewRows() []map[string]any {
	var out []map[string]any
	for _, row := range h.rows() {
		if row["phase"] != PhaseChainEnd {
			out = append(out, row)
		}
	}
	return out
}

// releases is every release row written so far.
func (h *harness) releases() []map[string]any {
	var out []map[string]any
	for _, row := range h.rows() {
		if row["phase"] == PhaseChainEnd {
			out = append(out, row)
		}
	}
	return out
}

func TestCleanPassAllows(t *testing.T) {
	h := newHarness(t, findingReply("NO FINDINGS"))
	d := h.handle()
	if d.Kind != Allow {
		t.Fatalf("Kind = %v, want Allow", d.Kind)
	}
	if d.LedgerError != nil {
		t.Fatalf("ledger error: %v", d.LedgerError)
	}
	row := h.lastRow()
	if row["phase"] != "clean" {
		t.Errorf("phase = %v, want clean", row["phase"])
	}
	if row["channel"] != ChannelPreToolUse {
		t.Errorf("channel = %v, want %s — a reader must be able to tell an absent "+
			"field from a lost one", row["channel"], ChannelPreToolUse)
	}
	if row["instrument"] != "stub-model/2/"+PromptDigest()+"/go-findings-v6-shell" {
		t.Errorf("instrument = %v — it must name the reviewer that actually ran", row["instrument"])
	}
	if row["diff_file"] == nil {
		t.Error("a reviewed round must save its diff beside the log")
	}
}

func TestRowCarriesTheInstrumentByDimension(t *testing.T) {
	h := newHarness(t, findingReply("NO FINDINGS"))
	h.cfg.ReviewerEffort = "high"
	h.handle()
	row := h.lastRow()
	if row["instrument"] != "stub-model/2/"+PromptDigest()+"/go-findings-v6-shell/high" {
		t.Errorf("instrument = %v — a set effort is the fifth segment", row["instrument"])
	}
	fields, ok := row["instrument_fields"].(map[string]any)
	if !ok {
		t.Fatalf("instrument_fields = %v; want an object a grader can read by key", row["instrument_fields"])
	}
	want := map[string]any{
		"provider": "stub", "model": "stub-model", "effort": "high",
		"runs": float64(2), "prompt_digest": PromptDigest(), "engine": "go-findings-v6-shell",
	}
	for key, value := range want {
		if fields[key] != value {
			t.Errorf("instrument_fields[%q] = %v, want %v", key, fields[key], value)
		}
	}
}

func TestFindingsDeny(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	d := h.handle()
	if d.Kind != Deny {
		t.Fatalf("Kind = %v, want Deny", d.Kind)
	}
	if !strings.Contains(d.Reason, oneFinding) {
		t.Error("the deny must carry the reviewers' raw output")
	}
	wantNote := "[commit-gate] Commit blocked — 2 of 2 reviewers returned 2 finding(s), " +
		"duplicates included, on a diff of 1 changed file(s). Only the agent sees the " +
		"findings; expect its answer to each one in its reply. Blocking round 1 of at most 4."
	if d.SystemMessage != wantNote {
		t.Errorf("operator receipt:\n got %q\nwant %q", d.SystemMessage, wantNote)
	}
	row := h.lastRow()
	if row["phase"] != "deny" || row["finding_slots"] != float64(2) {
		t.Errorf("phase=%v finding_slots=%v, want deny/2", row["phase"], row["finding_slots"])
	}
	if row["severity_lines_loose"] == nil {
		t.Error("the loose count must ride the row for measurement")
	}
}

// The chain's real stop: a retry whose diff is byte-identical was already reviewed, so
// a re-review would read no new code.
func TestUnchangedRetryEndsChain(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first round Kind = %v, want Deny", d.Kind)
	}
	d := h.handle()
	if d.Kind != ContextOnly {
		t.Fatalf("retry Kind = %v, want ContextOnly — the chain end must not also start "+
			"auto-approving, and the agent must still be told the gate stopped", d.Kind)
	}
	if !strings.Contains(d.SystemMessage, "identical to the one the reviewers already read") {
		t.Errorf("the receipt must say why the chain ended: %q", d.SystemMessage)
	}
	if !strings.HasPrefix(receiptSentence(d.Reason), receiptSentence(d.SystemMessage)+"\n\n") {
		t.Errorf("both channels carry one sentence: %q vs %q", d.Reason, d.SystemMessage)
	}
	retry := h.lastRow()
	if retry["phase"] != "retry" || retry["diff_changed"] != false {
		t.Errorf("retry row = %v, want phase retry with diff_changed false", retry)
	}
	if retry["ledger_expected"] != true {
		t.Error("a fired gate expects a ledger, and that expectation rides the row")
	}
	// A third attempt presents the same diff the gate cleared, so it must not re-enter
	// as firing 1 and re-review adjudicated code.
	third := h.handle()
	if third.Kind != ContextOnly || !strings.Contains(third.SystemMessage, "already ended on this exact diff") {
		t.Errorf("third attempt = %v / %q, want the cleared-diff skip", third.Kind, third.SystemMessage)
	}
	if strings.Contains(third.SystemMessage, "passed") {
		t.Errorf("the reviewers blocked this diff, so the skip must not call it passed: %q", third.SystemMessage)
	}
	if got := h.lastRow()["phase"]; got != "skip-cleared" {
		t.Errorf("phase = %v, want skip-cleared — an invisible skip corrupts the log in "+
			"the direction that flatters the gate", got)
	}
}

func TestChainCarriesOneIDThroughItsRounds(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	first := h.handle()
	writeFileAt(t, h.repo, "a.py", lines(120)+"fixed = 1\n")
	gitCmd(t, h.repo, "add", "-A")
	second := h.handle()
	rows := h.rows()
	id, _ := rows[0]["chain_id"].(string)
	if len(id) != 8 {
		t.Fatalf("the first deny carries no chain ID: %v", rows[0])
	}
	for _, row := range rows {
		if row["chain_id"] != id {
			t.Errorf("%v row chain_id = %v, want %s", row["phase"], row["chain_id"], id)
		}
	}
	for _, d := range []Decision{first, second} {
		if !strings.Contains(d.Reason, "review sequence #"+id+", subject**") {
			t.Errorf("the header the agent copies must carry the chain ID %s", id)
		}
	}
}

func TestChainSavedWithoutAnIDStaysWithoutOne(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	h.handle()
	chain := NewChain(h.cfg, ChainKey{Actor: "session-1", Repo: h.repo})
	state := chain.Load()
	state.ChainID = ""
	if err := chain.Save(state); err != nil {
		t.Fatal(err)
	}
	writeFileAt(t, h.repo, "a.py", lines(120)+"fixed = 1\n")
	gitCmd(t, h.repo, "add", "-A")
	d := h.handle()
	if !strings.Contains(d.Reason, "review sequence, subject**") {
		t.Error("a chain from before IDs renders its header without one")
	}
	rows := h.rows()
	for _, row := range rows[1:] {
		if _, ok := row["chain_id"]; ok {
			t.Errorf("%v row of a legacy chain carries chain_id %v", row["phase"], row["chain_id"])
		}
	}
}

// A retry whose diff CHANGED reviews code no reviewer has seen, so the gate re-fires.
func TestChangedRetryRefires(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first round Kind = %v, want Deny", d.Kind)
	}
	writeFileAt(t, h.repo, "a.py", lines(120)+"fixed = 1\n")
	gitCmd(t, h.repo, "add", "-A")

	d := h.handle()
	if d.Kind != Deny {
		t.Fatalf("second round Kind = %v, want Deny", d.Kind)
	}
	if !strings.Contains(d.SystemMessage, "Blocking round 2 of at most") {
		t.Errorf("the receipt must name round 2: %q", d.SystemMessage)
	}
	if !strings.Contains(d.Reason, "This is firing 2 of at most") {
		t.Error("firing 2 must carry the round note that makes a repeat cheap to dismiss")
	}
}

// The cap stops the BLOCKING chain, not the reading of the last round's fixes.
func TestCapEndsWithTerminalReview(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	h.cfg.MaxFirings, h.cfg.FinalReview = 2, true
	for round := 1; round <= 2; round++ {
		if d := h.handle(); d.Kind != Deny {
			t.Fatalf("round %d Kind = %v, want Deny", round, d.Kind)
		}
		writeFileAt(t, h.repo, "a.py", lines(120+round)+"fix\n")
		gitCmd(t, h.repo, "add", "-A")
	}
	d := h.handle()
	if d.Kind != ContextOnly {
		t.Fatalf("capped Kind = %v, want ContextOnly — the commit keeps its normal "+
			"permission path while the findings still reach the agent", d.Kind)
	}
	if !strings.Contains(d.Reason, "ENDED at its") {
		t.Error("the terminal message must say the chain ended and is not blocking")
	}
	if !strings.HasPrefix(d.SystemMessage, "[commit-gate] Commit not blocked — the review "+
		"sequence reached its limit of 2 blocking rounds.") {
		t.Errorf("the operator line must lead with the commit's fate: %q", d.SystemMessage)
	}
	if got := h.lastRow()["phase"]; got != "cap" {
		t.Errorf("phase = %v, want cap", got)
	}
}

// Every reviewer unavailable means the change went through unreviewed, and a pass the
// log does not carry reads as a change that never happened.
func TestAllReviewersUnavailableLogsUngated(t *testing.T) {
	h := newHarness(t, RawRun{Outcome: OutcomeTimeout, Detail: "no response"})
	d := h.handle()
	if d.Kind != Allow {
		t.Fatalf("Kind = %v, want Allow — the gate fails open", d.Kind)
	}
	if !strings.Contains(d.SystemMessage, "NOT reviewed") {
		t.Errorf("the operator must be told the change was not reviewed: %q", d.SystemMessage)
	}
	row := h.lastRow()
	if row["phase"] != "ungated" || row["reviewers"] != float64(0) {
		t.Errorf("row = %v, want phase ungated with 0 reviewers", row)
	}
	outcomes := row["reviewer_outcomes"].(map[string]any)
	if outcomes["timeout"] != float64(2) {
		t.Errorf("reviewer_outcomes = %v — a thin panel must be diagnosable from the "+
			"ledger alone", outcomes)
	}
	// Nothing was reviewed, so nothing is cleared: the next attempt must review.
	if h.reviewer.calls != 2 {
		t.Fatalf("reviewer calls = %d, want 2", h.reviewer.calls)
	}
	h.handle()
	if h.reviewer.calls != 4 {
		t.Error("an ungated pass must not write a cleared record")
	}
}

func TestProseOnlySkips(t *testing.T) {
	cfg := Defaults()
	cfg.StateDir = t.TempDir()
	repo := buildRepo(t, map[string]string{"NOTES.md": lines(120)})
	reviewer := &stubReviewer{replies: []RawRun{findingReply(oneFinding)}}
	engine := NewEngine(cfg, reviewer)
	d := engine.Handle(context.Background(), Request{
		Repo: repo, Actor: "s", Channel: ChannelPreToolUse, SessionID: "s",
		Spec: DiffSpec{StagedOnly: true}, Message: "notes",
	})
	if d.Kind != ContextOnly {
		t.Fatalf("Kind = %v, want ContextOnly — a skip rules nothing and still says so", d.Kind)
	}
	if reviewer.calls != 0 {
		t.Errorf("reviewer ran %d times on a prose-only change", reviewer.calls)
	}
	raw, err := os.ReadFile(filepath.Join(cfg.StateDir, filepath.Base(cfg.LogFile())))
	if err != nil {
		t.Fatalf("the skip must still be logged: %v", err)
	}
	if !strings.Contains(string(raw), `"phase":"skip-prose"`) {
		t.Errorf("row = %s, want a skip-prose phase", raw)
	}
	if !strings.Contains(d.SystemMessage, "not reviewed") || !strings.Contains(d.SystemMessage, "prose") {
		t.Errorf("SystemMessage = %q; the operator must be told the commit was skipped and why", d.SystemMessage)
	}
	if d.Reason != d.SystemMessage {
		t.Errorf("both channels carry one receipt: %q vs %q", d.Reason, d.SystemMessage)
	}
}

// Any non-empty diff is reviewed: a one-character change can carry the most
// consequence.
func TestAOneLineDiffIsReviewed(t *testing.T) {
	cfg := Defaults()
	cfg.StateDir = t.TempDir()
	repo := buildRepo(t, map[string]string{"a.py": "x\n"})
	reviewer := &stubReviewer{replies: []RawRun{findingReply("NO FINDINGS")}}
	NewEngine(cfg, reviewer).Handle(context.Background(), Request{
		Repo: repo, Actor: "s", Channel: ChannelPreToolUse, SessionID: "s",
		Spec: DiffSpec{StagedOnly: true}, Message: "small",
	})
	if reviewer.calls == 0 {
		t.Fatal("a one-line diff was not reviewed")
	}
}

// An empty diff is skipped with a receipt and a row.
func TestAnEmptyDiffSkipIsLoggedAndNamed(t *testing.T) {
	cfg := Defaults()
	cfg.StateDir = t.TempDir()
	repo := buildRepo(t, map[string]string{"package-lock.json": "lock\n"})
	reviewer := &stubReviewer{replies: []RawRun{findingReply(oneFinding)}}
	d := NewEngine(cfg, reviewer).Handle(context.Background(), Request{
		Repo: repo, Actor: "s", Channel: ChannelPreToolUse, SessionID: "s",
		Spec: DiffSpec{StagedOnly: true}, Message: "locks",
	})
	if d.Kind != ContextOnly || reviewer.calls != 0 {
		t.Fatalf("Kind = %v after %d reviewer calls; want an unreviewed ContextOnly skip", d.Kind, reviewer.calls)
	}
	for _, want := range []string{"not reviewed", "the diff is empty", `"locks"`} {
		if !strings.Contains(d.SystemMessage, want) {
			t.Errorf("SystemMessage = %q; missing %q", d.SystemMessage, want)
		}
	}
	raw, err := os.ReadFile(cfg.LogFile())
	if err != nil || !strings.Contains(string(raw), `"phase":"skip-empty"`) {
		t.Errorf("the skip row must still be written: %s (%v)", raw, err)
	}
}

// A sidecar failure precedes the row, so it rides that same row rather than being
// swallowed. The gate is an ephemeral process and cannot carry it anywhere else.
func TestSidecarFailureRidesTheRow(t *testing.T) {
	cfg := Defaults()
	cfg.StateDir = t.TempDir()
	ledger := NewLedger(cfg)
	// A file where the diffs directory must go, so the write cannot succeed.
	if err := os.WriteFile(cfg.DiffDir(), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fields := ledger.SaveDiff("s", 1, "diff"); len(fields) != 0 {
		t.Errorf("SaveDiff = %v, want no fields when the write failed", fields)
	}
	if err := ledger.Log(Row{"phase": "deny"}); err != nil {
		t.Fatalf("the row itself must still be written: %v", err)
	}
	raw, err := os.ReadFile(cfg.LogFile())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "gate_errors") {
		t.Errorf("row = %s, want the sidecar failure recorded on it", raw)
	}
}

// A failure of the ledger append itself has no disk to record on, so it is returned for
// the adapter to report on the operator channel.
func TestLedgerAppendFailureIsReturned(t *testing.T) {
	cfg := Defaults()
	cfg.StateDir = filepath.Join(t.TempDir(), "blocked", "state")
	if err := os.MkdirAll(filepath.Dir(cfg.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.StateDir, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NewLedger(cfg).Log(Row{"phase": "deny"}); err == nil {
		t.Error("a ledger append that cannot happen must be reported, not swallowed")
	}
}

// A shard that ends in half a row, as a crash mid-append leaves it, must not swallow
// the next row.
func TestLedgerRowAfterATruncatedLineParses(t *testing.T) {
	cfg := Defaults()
	cfg.StateDir = t.TempDir()
	if err := os.WriteFile(cfg.LogFile(), []byte(`{"ts":1,"phase":"cle`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NewLedger(cfg).Log(Row{"phase": "deny"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(cfg.LogFile())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	var row map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &row); err != nil || row["phase"] != "deny" {
		t.Errorf("the new row does not parse on its own line (%v):\n%s", err, raw)
	}
}

// The chain's changed-since-last-round test keys on the RAW diff. Two different
// versions of one over-budget file render to the same stat block, so a rendered
// comparison would end the chain on "byte-identical" without reading the fix.
func TestRetryOnOverBudgetFileSeesTheEdit(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding), findingReply("NO FINDINGS"))
	h.cfg.MaxDiffChars = 500
	h.repo = buildRepo(t, map[string]string{"a.py": lines(300)})
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	// An edit of the same byte length: the stat block and the raw char count both
	// stay put, so only the raw text itself can report the change.
	writeFileAt(t, h.repo, "a.py", strings.Replace(lines(300), "line x", "line y", 1))
	gitCmd(t, h.repo, "add", "-A")
	d := h.handle()
	if d.Kind != Allow {
		t.Fatalf("retry Kind = %v, want Allow — the retry diff differs and must be reviewed", d.Kind)
	}
	row := h.lastRow()
	if row["phase"] != "clean" {
		t.Fatalf("phase = %v, want clean — a re-review, not a byte-identical chain end", row["phase"])
	}
}

// withHistory gives the harness a repo that has a HEAD, so a diff against the working
// tree resolves. buildRepo alone leaves the first tree staged and unrecorded.
func (h *harness) withHistory() {
	h.t.Helper()
	root := buildRepo(h.t, map[string]string{"a.py": lines(120)})
	gitCmd(h.t, root, verb, "-m", "base")
	writeFileAt(h.t, root, "a.py", lines(200))
	gitCmd(h.t, root, "add", "-A")
	h.repo = root
}

// A round reviewed on the working tree, retried by a command that reads the index,
// with edits still unstaged: the retry can be reading code from before the fixes and
// nothing in the diff says so, so the agent has to be told.
func TestRetryReadingAStaleIndexTellsTheAgent(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding), findingReply("NO FINDINGS"))
	h.withHistory()
	h.spec = DiffSpec{}
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	// The fix lands in the working tree and is never staged.
	writeFileAt(t, h.repo, "a.py", lines(160))
	h.spec = DiffSpec{StagedOnly: true}
	d := h.handle()
	if !strings.Contains(d.Reason, "REVIEWS THE INDEX") {
		t.Fatalf("Reason did not carry the stale-index notice: %q", d.Reason)
	}
	if d.Kind == Allow {
		t.Error("Kind = Allow — a commit reviewed on a possibly stale index must not " +
			"also skip the permission prompt")
	}
	var retry map[string]any
	for _, row := range h.rows() {
		if row["phase"] == "retry" {
			retry = row
		}
	}
	if retry == nil || retry["spec_changed"] != true {
		t.Fatalf("retry row = %v, want spec_changed true", retry)
	}
}

// Staging everything and then re-issuing the bare command is the ordinary way to
// recover from a denied bundle. Nothing is left unstaged there, so the notice must
// stay quiet even though the two commands read different trees.
func TestRetryAfterStagingEverythingIsQuiet(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding), findingReply("NO FINDINGS"))
	h.withHistory()
	h.spec = DiffSpec{}
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	writeFileAt(t, h.repo, "a.py", lines(160))
	writeFileAt(t, h.repo, "scratch.txt", "untracked, and nobody's fix\n")
	gitCmd(t, h.repo, "add", "a.py")
	h.spec = DiffSpec{StagedOnly: true}
	d := h.handle()
	if strings.Contains(d.Reason, "REVIEWS THE INDEX") {
		t.Fatalf("stale-index notice fired on a fully staged retry: %q", d.Reason)
	}
	if d.Kind != Allow {
		t.Fatalf("Kind = %v, want Allow", d.Kind)
	}
}

// Every path that lets a commit through tells the AGENT so. Silence in the agent's
// context reads as a gate that never ran, and the identity has to name this commit:
// PreToolUse fires before git, so there is no hash yet and the diff digest stands in.
func TestACleanReviewReachesTheAgentWithItsIdentity(t *testing.T) {
	h := newHarness(t, findingReply("NO FINDINGS"))
	d := h.handle()
	if d.Kind != Allow {
		t.Fatalf("Kind = %v, want Allow — a clean review keeps its auto-approval", d.Kind)
	}
	raw := stagedDiff(t, h.cfg, h.repo)
	for _, want := range []string{filepath.Base(h.repo), "subject", Digest(raw), "found nothing"} {
		if !strings.Contains(d.Reason, want) {
			t.Errorf("receipt %q is missing %q", d.Reason, want)
		}
	}
	if strings.Contains(d.Reason, "correct") == false {
		t.Error("the receipt must say the review ran, not that the change is sound")
	}
	wantUser := fmt.Sprintf("[commit-gate] %s \"subject\": 2 reviewers read this diff and "+
		"found nothing — commit proceeds.", filepath.Base(h.repo))
	if d.SystemMessage != wantUser {
		t.Errorf("operator receipt:\n got %q\nwant %q", d.SystemMessage, wantUser)
	}
}

// receiptSentence returns what a receipt says after the commit it names.
func receiptSentence(receipt string) string {
	_, sentence, _ := strings.Cut(receipt, ": ")
	return sentence
}

// headerLine is the ledger header line a gate message hands the agent.
func headerLine(t *testing.T, text string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "**"+LedgerHeader) {
			return line
		}
	}
	t.Fatalf("no ledger header line in:\n%s", text)
	return ""
}

// Every receipt that ends a chain which blocked says the ledger is due now and repeats
// the deny's header line; a clean first review blocked nothing and owes no ledger, and
// the cap's terminal review carries the instruction in its own template only.
func TestChainEndReceiptsSayTheLedgerIsDue(t *testing.T) {
	const due = "its ledger is due NOW"
	clean := newHarness(t, findingReply("NO FINDINGS"))
	if d := clean.handle(); d.Kind != Allow || strings.Contains(d.Reason, due) {
		t.Errorf("clean first review = %v / %q, want Allow with no ledger instruction", d.Kind, d.Reason)
	}

	stage := func(h *harness) {
		writeFileAt(t, h.repo, "a.py", lines(160))
		gitCmd(t, h.repo, "add", "-A")
	}
	for _, tc := range []struct {
		name  string
		cap   int
		retry RawRun
		edit  func(h *harness)
		phase string
		note  bool
	}{
		{"unchanged retry", 0, findingReply(oneFinding), func(*harness) {}, "retry", true},
		{"clean re-review", 0, findingReply("NO FINDINGS"), stage, "clean", true},
		{"no reviewer answered", 0, RawRun{Outcome: OutcomeTimeout, Detail: "no response"}, stage, "ungated", true},
		{"prose-only retry", 0, findingReply(oneFinding), func(h *harness) {
			gitCmd(t, h.repo, "rm", "-q", "-f", "a.py")
			writeFileAt(t, h.repo, "NOTES.md", lines(160))
			gitCmd(t, h.repo, "add", "-A")
		}, "skip-prose", true},
		{"cap, final review clean", 1, findingReply("NO FINDINGS"), stage, "cap", true},
		{"cap, final review finds", 1, findingReply(oneFinding), stage, "cap", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, findingReply(oneFinding))
			h.cfg.FinalReview = true
			if tc.cap > 0 {
				h.cfg.MaxFirings = tc.cap
			}
			deny := h.handle()
			if deny.Kind != Deny {
				t.Fatalf("first round Kind = %v, want Deny", deny.Kind)
			}
			h.reviewer.replies = []RawRun{tc.retry}
			h.reviewer.calls = 0
			tc.edit(h)
			d := h.handle()
			if got := h.lastRow()["phase"]; got != tc.phase {
				t.Fatalf("phase = %v, want %s", got, tc.phase)
			}
			if d.Kind == Deny || strings.Contains(d.SystemMessage, due) {
				t.Fatalf("chain end = %v / %q, want a non-blocking end with the instruction "+
					"for the agent alone", d.Kind, d.SystemMessage)
			}
			if got := strings.Count(d.Reason, due); got != map[bool]int{true: 1, false: 0}[tc.note] {
				t.Fatalf("ledger instructions = %d in %q", got, d.Reason)
			}
			if !tc.note {
				return
			}
			if !strings.Contains(d.Reason, "each of the 1 round(s) that blocked") {
				t.Errorf("the instruction must count the blocking rounds: %q", d.Reason)
			}
			if got, want := headerLine(t, d.Reason), headerLine(t, deny.Reason); got != want {
				t.Errorf("header line = %q, want the deny's %q", got, want)
			}
		})
	}
}

// A retry that reads the WORKING TREE sees every edit the last round saw and more. It
// hides nothing, so it earns no notice and keeps its auto-approval.
func TestRetryReadingTheWorkingTreeIsQuiet(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding), findingReply("NO FINDINGS"))
	h.withHistory()
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	writeFileAt(t, h.repo, "a.py", lines(160))
	h.spec = DiffSpec{}
	d := h.handle()
	if strings.Contains(d.Reason, "REVIEWS THE INDEX") {
		t.Fatalf("a working-tree read hides nothing, so it earns no notice: %q", d.Reason)
	}
	if d.Kind != Allow {
		t.Fatalf("Kind = %v, want Allow", d.Kind)
	}
}

// The denied bundle never ran its own staging step, so a bare retry finds nothing
// staged at all. That empty index IS the drift, and a silent gate hides it in the one
// case that most needs saying.
func TestBareRetryOnAnEmptyIndexIsNotSilent(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding), findingReply("NO FINDINGS"))
	h.withHistory()
	gitCmd(t, h.repo, "reset", "-q")
	h.spec = DiffSpec{}
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	h.spec = DiffSpec{StagedOnly: true}
	d := h.handle()
	if d.Kind == Silent {
		t.Fatal("Kind = Silent — the empty index is exactly what the agent must be told about")
	}
	if !strings.Contains(d.Reason, "REVIEWS THE INDEX") {
		t.Fatalf("Reason did not carry the stale-index notice: %q", d.Reason)
	}
}

// stagePartOfTheFix moves the index past the denied round and leaves the rest of the
// edit unstaged, then reads the index: the miss the stale-index notice names.
func (h *harness) stagePartOfTheFix() {
	h.t.Helper()
	writeFileAt(h.t, h.repo, "a.py", lines(240))
	gitCmd(h.t, h.repo, "add", "-A")
	writeFileAt(h.t, h.repo, "a.py", lines(260))
	h.spec = DiffSpec{StagedOnly: true}
}

// assertNothingCleared fails when a cleared record names the staged diff, which would
// let a diff the agent was warned about skip the gate next time.
func (h *harness) assertNothingCleared() {
	h.t.Helper()
	chain := NewChain(h.cfg, ChainKey{Actor: "session-1", Repo: h.repo})
	if record := chain.LoadCleared(stagedDiff(h.t, h.cfg, h.repo)); record != nil {
		h.t.Error("a cleared record was written for a diff the agent was warned about")
	}
}

// A retry reading the index while edits sit unstaged carries the notice on every path
// out, the byte-identical chain end included — and that end must not write a cleared
// record, which would let the same stale diff skip the gate outright next time.
func TestTheChainEndOnAStaleIndexWarnsAndClearsNothing(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	h.withHistory()
	h.spec = DiffSpec{}
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	// The fix lands in the working tree and is never staged, so the index still holds
	// exactly the diff round 1 was denied on.
	writeFileAt(t, h.repo, "a.py", lines(160))
	h.spec = DiffSpec{StagedOnly: true}
	d := h.handle()
	if !strings.Contains(d.Reason, "REVIEWS THE INDEX") {
		t.Fatalf("the chain end lost the notice: %q", d.Reason)
	}
	if d.Kind == Allow {
		t.Error("Kind = Allow — a commit reviewed on a possibly stale index must not " +
			"also skip the permission prompt")
	}
	h.assertNothingCleared()
}

// Nothing is reviewed on an empty-index pass, so the round awaiting an answer is still
// awaiting one. Without this the agent follows the notice into a brand-new chain, and
// the firing count and the cap start over.
func TestTheEmptyIndexNoticeKeepsTheChain(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	h.withHistory()
	gitCmd(t, h.repo, "reset", "-q")
	h.spec = DiffSpec{}
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	h.spec = DiffSpec{StagedOnly: true}
	quiet := h.handle()
	chain := NewChain(h.cfg, ChainKey{Actor: "session-1", Repo: h.repo})
	state := chain.Load()
	// The receipt names the DENIED round, both halves. This pass read an empty diff,
	// so its own digest would name nothing.
	if !strings.Contains(quiet.Reason, Digest(state.Diff)) {
		t.Errorf("receipt %q does not name the denied round's diff", quiet.Reason)
	}
	if !strings.Contains(quiet.Reason, "firing 1") {
		t.Errorf("receipt %q does not name the round still awaiting an answer", quiet.Reason)
	}
	if !chain.Pending(state) {
		t.Fatal("the chain was dropped — the next commit starts over at firing 1")
	}
	if state.Firing != 1 {
		t.Errorf("Firing = %d, want 1 — the pass reviewed nothing and must not count",
			state.Firing)
	}
}

// The clean-review path under a stale index, which the chain-end test cannot reach: the
// index has to differ from the denied round for a review to happen at all. The notice
// rides the clean pass, and that pass writes no cleared record.
func TestACleanReviewOnAStaleIndexWarnsAndClearsNothing(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding), findingReply("NO FINDINGS"))
	h.withHistory()
	h.spec = DiffSpec{}
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	// Part of the work is staged, so the index moved and the round reviews something.
	// The rest stays unstaged, which is the miss the notice names.
	h.stagePartOfTheFix()
	d := h.handle()
	if !strings.Contains(d.Reason, "REVIEWS THE INDEX") {
		t.Fatalf("the clean pass lost the notice: %q", d.Reason)
	}
	if d.Kind == Allow {
		t.Error("Kind = Allow — a clean review of a possibly stale index must not also " +
			"skip the permission prompt")
	}
	if row := h.lastRow(); row["phase"] != "clean" {
		t.Fatalf("phase = %v, want clean — the index moved, so a review had to run",
			row["phase"])
	}
	h.assertNothingCleared()
}

// The capped pass is the last place the notice can reach the agent, and the last place
// a stale diff can be blessed for reuse, with the final review on or off.
func TestTheCappedPassOnAStaleIndexWarnsAndClearsNothing(t *testing.T) {
	for phase, final := range map[string]bool{"cap": true, "skip-cap": false} {
		t.Run(phase, func(t *testing.T) {
			h := newHarness(t, findingReply(oneFinding))
			h.withHistory()
			h.cfg.MaxFirings, h.cfg.FinalReview = 1, final
			h.spec = DiffSpec{}
			if d := h.handle(); d.Kind != Deny {
				t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
			}
			h.reviewer.replies = []RawRun{findingReply("NO FINDINGS")}
			h.reviewer.calls = 0
			h.stagePartOfTheFix()
			d := h.handle()
			if !strings.Contains(d.Reason, "REVIEWS THE INDEX") {
				t.Fatalf("the capped pass lost the notice: %q", d.Reason)
			}
			if row := h.lastRow(); row["phase"] != phase {
				t.Fatalf("phase = %v, want %s", row["phase"], phase)
			}
			h.assertNothingCleared()
		})
	}
}

// With the final review off, the commit after the limit lands unreviewed: no reviewer
// runs, both receipts and the next commit of the same diff say so, and the ledger owes
// the blocking round alone.
func TestNoReviewRunsAfterTheLimitByDefault(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	h.cfg.MaxFirings = 1
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("round 1 Kind = %v, want Deny", d.Kind)
	}
	writeFileAt(t, h.repo, "a.py", lines(121)+"fix\n")
	gitCmd(t, h.repo, "add", "-A")
	h.reviewer.calls = 0
	d := h.handle()
	if d.Kind != ContextOnly || h.reviewer.calls != 0 {
		t.Fatalf("Kind = %v with %d reviewer calls, want ContextOnly with none", d.Kind, h.reviewer.calls)
	}
	for _, text := range []string{d.Reason, d.SystemMessage} {
		if !strings.Contains(text, "limit of 1 blocking round. This diff was NOT reviewed") {
			t.Errorf("the receipt does not say the diff is unreviewed: %q", text)
		}
	}
	for _, want := range []string{"ledger is due NOW", "Say in your ledger that the last diff was not reviewed."} {
		if !strings.Contains(d.Reason, want) {
			t.Errorf("the agent is not told %q: %q", want, d.Reason)
		}
	}
	if row := h.lastRow(); row["phase"] != "skip-cap" || row["max_firings"] != float64(1) || !NonReviewPhases["skip-cap"] {
		t.Errorf("row = %v, want a skip-cap row that counts as no review", row)
	}
	releases := h.releases()
	if len(releases) != 1 || releases[0]["blocks"] != float64(1) || releases[0]["terminal_round"] != nil {
		t.Errorf("release rows = %v, want one blocking round and no terminal round", releases)
	}
	again := h.handle()
	if h.reviewer.calls != 0 || !strings.Contains(again.SystemMessage, "NOT reviewed — ") ||
		!strings.Contains(again.SystemMessage, "it was not reviewed") {
		t.Errorf("the same diff again: %d calls, %q", h.reviewer.calls, again.SystemMessage)
	}
}

func TestADenyCarriesThePendingAddendumNotice(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	writeFileAt(t, h.repo, ".steer/hooks/steer-manifest.json", addendumManifest(t, map[string]string{"nit": "ignore foo"}))
	d := h.handle()
	if d.Kind != Deny || !strings.Contains(d.Reason, `Uncommitted project review-addendum changes (added: "nit")`) {
		t.Fatalf("Kind = %v, Reason = %q", d.Kind, d.Reason)
	}
}

func TestAnAllowCarriesNoPendingAddendumNotice(t *testing.T) {
	h := newHarness(t, findingReply("NO FINDINGS"))
	writeFileAt(t, h.repo, ".steer/hooks/steer-manifest.json", addendumManifest(t, map[string]string{"nit": "ignore foo"}))
	if d := h.handle(); d.Kind != Allow || strings.Contains(d.Reason, "review-addendum") {
		t.Fatalf("Kind = %v, Reason = %q", d.Kind, d.Reason)
	}
}

// Each path that lets a blocked sequence's commit through writes one release row naming
// the ledger the agent owes; a path that blocks again, rules nothing, or keeps the
// sequence pending writes none.
func TestReleaseRowsMarkEachEndOfABlockedSequence(t *testing.T) {
	stage := func(h *harness) {
		writeFileAt(t, h.repo, "a.py", lines(160))
		gitCmd(t, h.repo, "add", "-A")
	}
	unavailable := RawRun{Outcome: OutcomeTimeout, Detail: "no response"}
	for _, tc := range []struct {
		name     string
		cap      int
		retry    RawRun
		edit     func(h *harness)
		released bool
		terminal int
	}{
		{"unchanged retry", 0, findingReply(oneFinding), func(*harness) {}, true, 0},
		{"clean re-review", 0, findingReply("NO FINDINGS"), stage, true, 0},
		{"no reviewer answered", 0, unavailable, stage, true, 0},
		{"prose-only retry", 0, findingReply(oneFinding), func(h *harness) {
			gitCmd(t, h.repo, "rm", "-q", "-f", "a.py")
			writeFileAt(t, h.repo, "NOTES.md", lines(160))
			gitCmd(t, h.repo, "add", "-A")
		}, true, 0},
		{"another denial", 0, findingReply(oneFinding), stage, false, 0},
		{"cap, final review clean", 1, findingReply("NO FINDINGS"), stage, true, 0},
		{"cap, every reviewer unavailable", 1, unavailable, stage, true, 0},
		{"cap, final review finds", 1, findingReply(oneFinding), stage, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, findingReply(oneFinding))
			h.turnKey, h.turnID = "prompt_id", "turn-7"
			h.cfg.FinalReview = true
			if tc.cap > 0 {
				h.cfg.MaxFirings = tc.cap
			}
			deny := h.handle()
			if deny.Kind != Deny || len(h.releases()) != 0 {
				t.Fatalf("first round = %v with %d release rows, want a deny and none", deny.Kind, len(h.releases()))
			}
			h.reviewer.replies = []RawRun{tc.retry}
			h.reviewer.calls = 0
			tc.edit(h)
			d := h.handle()
			rows := h.releases()
			if !tc.released {
				if len(rows) != 0 {
					t.Fatalf("%v wrote release rows %v", d.Kind, rows)
				}
				return
			}
			if len(rows) != 1 {
				t.Fatalf("%d release rows, want 1: %v", len(rows), h.rows())
			}
			row := rows[0]
			chainID := h.lastRow()["chain_id"]
			want := map[string]any{
				"blocks": float64(1), "chain_id": chainID, "session_id": "session-1", "actor": "session-1",
				"release_turn_key": "prompt_id", "release_turn": "turn-7", "release_turn_present": true,
				"release_thread": "", "subject": "subject", "repo": h.repo, "channel": ChannelPreToolUse,
				"ledger_header": headerLine(t, deny.Reason),
			}
			for key, value := range want {
				if row[key] != value {
					t.Errorf("%s = %v, want %v", key, row[key], value)
				}
			}
			if got, _ := row["terminal_round"].(float64); int(got) != tc.terminal {
				t.Errorf("terminal_round = %v, want %d", row["terminal_round"], tc.terminal)
			}
			if strings.Contains(d.SystemMessage, "Ledger backstop unavailable") {
				t.Errorf("a release with a turn ID carries the unavailable notice: %q", d.SystemMessage)
			}
		})
	}
}

// A first review that passes blocked nothing, and an empty-index pass keeps the
// sequence pending; neither owes a ledger yet.
//
// pins existing behaviour
func TestNoReleaseRowWithoutAnEndedBlockedSequence(t *testing.T) {
	clean := newHarness(t, findingReply("NO FINDINGS"))
	if d := clean.handle(); d.Kind != Allow || len(clean.releases()) != 0 {
		t.Errorf("clean first review = %v with release rows %v", d.Kind, clean.releases())
	}

	h := newHarness(t, findingReply(oneFinding))
	h.withHistory()
	gitCmd(t, h.repo, "reset", "-q")
	h.spec = DiffSpec{}
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	h.spec = DiffSpec{StagedOnly: true}
	h.handle()
	if rows := h.releases(); len(rows) != 0 {
		t.Errorf("the empty-index pass wrote release rows %v", rows)
	}
}

// A release whose request names a turn field but carries no value records the absence
// and tells the operator the backstop cannot act on the sequence.
func TestAReleaseWithoutATurnIDSaysTheBackstopIsUnavailable(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	h.turnKey = "turn_id"
	if d := h.handle(); d.Kind != Deny || strings.Contains(d.SystemMessage, "backstop") {
		t.Fatalf("deny = %v / %q, want a deny with no backstop notice", d.Kind, d.SystemMessage)
	}
	d := h.handle()
	if !strings.Contains(d.SystemMessage, "Ledger backstop unavailable for this sequence: PreToolUse supplied no usable turn_id.") {
		t.Errorf("system message = %q, want the unavailable notice", d.SystemMessage)
	}
	if strings.Contains(d.Reason, "backstop") {
		t.Errorf("the agent's copy carries the operator notice: %q", d.Reason)
	}
	rows := h.releases()
	if len(rows) != 1 || rows[0]["release_turn_present"] != false || rows[0]["release_turn"] != "" {
		t.Errorf("release rows = %v, want one recording an absent turn", rows)
	}
}

type endpointStub struct{ stubReviewer }

func (*endpointStub) Endpoint() string { return "api.example.com" }

// The engine stamps the endpoint the reviewer reports, the same way it stamps the
// model: the instrument names what ran.
type limitStub struct {
	stubReviewer
	limit int
}

func (s *limitStub) MaxPromptBytes() int { return s.limit }

// A reviewer that takes its prompt as one command-line argument gets a prompt under its
// byte limit even when the diff is under MaxDiffChars: the engine drops diff files to
// fit, and the prompt names them.
func TestAPromptOverTheReviewersLimitDropsDiffFilesToFit(t *testing.T) {
	h := newHarness(t, findingReply("NO FINDINGS"))
	h.repo = buildRepo(t, map[string]string{"a.py": lines(400), "b.py": lines(2000)})
	h.handle()
	whole := h.firstPrompt()
	limited := &limitStub{stubReviewer: stubReviewer{replies: h.reviewer.replies},
		limit: len(whole) - 4000}
	h.cfg.StateDir = t.TempDir()
	h.handleWith(limited)
	if len(limited.prompts) == 0 {
		t.Fatal("the reviewer was never called")
	}
	prompt := limited.prompts[0]
	if len(prompt) > limited.limit {
		t.Errorf("prompt is %d bytes, over the reviewer's limit of %d", len(prompt), limited.limit)
	}
	if !strings.Contains(prompt, "dropped 1 file(s) from the diff below to fit its budget") {
		t.Errorf("the prompt does not name the dropped file:\n%s", prompt[:min(len(prompt), 2000)])
	}
	name, _ := h.lastRow()["diff_file"].(string)
	saved, err := os.ReadFile(filepath.Join(h.cfg.DiffDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, string(saved)) {
		t.Error("the ledger saved a diff other than the one the prompt carried")
	}
}

func TestNewEngineStampsTheReviewersEndpoint(t *testing.T) {
	cfg := Defaults()
	if got := NewEngine(cfg, &stubReviewer{}).Config().ReviewerEndpoint; got != "" {
		t.Errorf("a CLI reviewer's endpoint = %q", got)
	}
	if got := NewEngine(cfg, &endpointStub{}).Config().ReviewerEndpoint; got != "api.example.com" {
		t.Errorf("an API reviewer's endpoint = %q", got)
	}
}

// TestOperatorNoticeRidesTheReceipt: a configured notice reaches the operator on a
// commit's receipt and stays out of the agent's reason.
func TestOperatorNoticeRidesTheReceipt(t *testing.T) {
	h := newHarness(t, findingReply("NO FINDINGS"))
	h.cfg.OperatorNotice = "[steer] notice"
	d := h.handle()
	if !strings.Contains(d.SystemMessage, "[steer] notice") {
		t.Errorf("SystemMessage = %q, want the notice", d.SystemMessage)
	}
	if strings.Contains(d.Reason, "[steer] notice") {
		t.Errorf("Reason = %q carries the operator notice", d.Reason)
	}
}

// A first round whose every finding is NITPICK lets the commit through with the reviews
// in the agent's context, writes a nitpick row, leaves no pending chain, and releases
// the sequence with round 1 as its terminal section and no blocking round.
func TestANitpickOnlyFirstRoundProceedsAndEndsTheSequence(t *testing.T) {
	h := newHarness(t, findingReply(nitpickFinding))
	h.turnKey, h.turnID = "prompt_id", "turn-7"
	d := h.handle()
	if d.Kind != ContextOnly || d.Receipt {
		t.Fatalf("Kind = %v, Receipt = %v; want ContextOnly carrying the nitpick template", d.Kind, d.Receipt)
	}
	for _, want := range []string{nitpickFinding, "nothing is blocked", "Its sections, in order: **Round 1, terminal**.",
		"**Round 1, terminal**", "ACCEPTED, not fixed"} {
		if !strings.Contains(d.Reason, want) {
			t.Errorf("the agent's text lacks %q", want)
		}
	}
	wantNote := "[commit-gate] Commit not blocked — 2 of 2 reviewers returned 2 finding(s), duplicates " +
		"included, all rated NITPICK, on a diff of 1 changed file(s). Only the agent sees the findings; " +
		"expect its ruling on each one in its reply."
	if d.SystemMessage != wantNote {
		t.Errorf("operator line:\n got %q\nwant %q", d.SystemMessage, wantNote)
	}
	row := h.lastRow()
	if row["phase"] != PhaseNitpick || row["finding_slots"] != float64(2) || row["firing"] != float64(1) {
		t.Errorf("row = %v, want a nitpick row with 2 slots at firing 1", row)
	}
	if sev, _ := row["severities"].(map[string]any); sev["NITPICK"] != float64(2) {
		t.Errorf("severities = %v, want 2 NITPICK", row["severities"])
	}
	for _, key := range []string{"diff_file", "severity_lines_loose", "reviews_off_format", "changed_paths", "reviewers"} {
		if _, ok := row[key]; !ok {
			t.Errorf("the nitpick row lacks %s", key)
		}
	}
	chain := NewChain(h.cfg, ChainKey{Actor: "session-1", Repo: h.repo})
	if chain.Pending(chain.Load()) {
		t.Error("a NITPICK-only round left the chain awaiting a retry")
	}
	raw := stagedDiff(t, h.cfg, h.repo)
	if record := chain.LoadCleared(raw); record == nil || record.Ending != ClearedNitpick {
		t.Errorf("cleared record = %+v, want one ending %s", record, ClearedNitpick)
	}
	releases := h.releases()
	if len(releases) != 1 {
		t.Fatalf("%d release rows, want 1", len(releases))
	}
	if r := releases[0]; r["blocks"] != float64(0) || r["terminal_round"] != float64(1) ||
		r["ledger_header"] != headerLine(t, d.Reason) || r["chain_id"] != row["chain_id"] {
		t.Errorf("release row = %v, want blocks 0, terminal round 1 and the template's header", r)
	}

	again := h.handle()
	if !strings.Contains(again.SystemMessage, "every finding the reviewers rated NITPICK") {
		t.Errorf("the same diff again = %q, want the cleared-diff skip naming its ending", again.SystemMessage)
	}
}

// A later round whose findings are all NITPICK ends a sequence that blocked: the
// release counts the blocking rounds and names this one terminal, and the round does not
// count toward the block limit, so the next commit starts a new sequence at round 1.
func TestANitpickOnlyLaterRoundReleasesTheBlockedSequence(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	h.cfg.MaxFirings = 2
	deny := h.handle()
	if deny.Kind != Deny {
		t.Fatalf("first round Kind = %v, want Deny", deny.Kind)
	}
	h.reviewer.replies = []RawRun{findingReply(nitpickFinding)}
	h.reviewer.calls = 0
	writeFileAt(t, h.repo, "a.py", lines(160))
	gitCmd(t, h.repo, "add", "-A")
	d := h.handle()
	if d.Kind != ContextOnly || !strings.Contains(d.Reason, "Its sections, in order: **Round 1, blocking**, **Round 2, terminal**.") {
		t.Fatalf("round 2 = %v / %q, want the nitpick template naming both sections", d.Kind, d.Reason)
	}
	if got := headerLine(t, d.Reason); got != headerLine(t, deny.Reason) {
		t.Errorf("header line = %q, want the deny's %q", got, headerLine(t, deny.Reason))
	}
	if row := h.lastRow(); row["phase"] != PhaseNitpick || row["firing"] != float64(2) {
		t.Errorf("row = %v, want a nitpick row at firing 2", row)
	}
	releases := h.releases()
	if len(releases) != 1 || releases[0]["blocks"] != float64(1) || releases[0]["terminal_round"] != float64(2) {
		t.Fatalf("release rows = %v, want one with blocks 1 and terminal round 2", releases)
	}

	h.reviewer.replies = []RawRun{findingReply(oneFinding)}
	h.reviewer.calls = 0
	writeFileAt(t, h.repo, "a.py", lines(200))
	gitCmd(t, h.repo, "add", "-A")
	next := h.handle()
	if next.Kind != Deny || !strings.Contains(next.SystemMessage, "Blocking round 1 of at most 2") {
		t.Errorf("next commit = %v / %q, want a new sequence at round 1", next.Kind, next.SystemMessage)
	}
}

// Under the stale-index notice a NITPICK-only round still reaches the agent with the
// notice, and writes no cleared record for the tree the notice questions.
func TestANitpickOnlyRoundOnAStaleIndexWarnsAndClearsNothing(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	h.withHistory()
	h.spec = DiffSpec{}
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("first firing Kind = %v, want Deny", d.Kind)
	}
	h.reviewer.replies = []RawRun{findingReply(nitpickFinding)}
	h.reviewer.calls = 0
	h.stagePartOfTheFix()
	d := h.handle()
	if row := h.lastRow(); row["phase"] != PhaseNitpick {
		t.Fatalf("phase = %v, want %s", row["phase"], PhaseNitpick)
	}
	if !strings.HasPrefix(d.Reason, StaleIndexNotice()) {
		t.Errorf("the nitpick round lost the notice: %q", d.Reason)
	}
	h.assertNothingCleared()
}

// A NITPICK-only round from a thin panel names the reviewers that did not answer.
func TestANitpickOnlyRoundNamesAThinPanel(t *testing.T) {
	h := newHarness(t, findingReply(nitpickFinding), RawRun{Outcome: OutcomeTimeout, Detail: "no response"})
	d := h.handle()
	if d.Kind != ContextOnly || !strings.Contains(d.SystemMessage, "1 of 2 reviewers returned 1 finding(s)") ||
		!strings.Contains(d.SystemMessage, " The other 1 did not answer (") {
		t.Errorf("operator line = %q, want the thin-panel clause", d.SystemMessage)
	}
}

// slowStub is a reviewer whose every run takes at least delay.
type slowStub struct {
	stubReviewer
	delay time.Duration
}

func (s *slowStub) Review(ctx context.Context, prompt, cwd string) RawRun {
	time.Sleep(s.delay)
	return s.stubReviewer.Review(ctx, prompt, cwd)
}

// TestReviewRowCarriesElapsedTime: a review row records each run's outcome and
// wall-clock time, and the time of the whole round.
func TestReviewRowCarriesElapsedTime(t *testing.T) {
	h := newHarness(t)
	slow := &slowStub{delay: 40 * time.Millisecond,
		stubReviewer: stubReviewer{replies: []RawRun{findingReply("NO FINDINGS")}}}
	NewEngine(h.cfg, slow).Handle(context.Background(), Request{
		Repo: h.repo, Actor: "session-1", Channel: ChannelPreToolUse,
		SessionID: "session-1", Spec: h.spec, Message: "subject",
	})
	row := h.lastRow()
	runs, _ := row["reviewer_runs"].([]any)
	if len(runs) != h.cfg.ReviewerRuns {
		t.Fatalf("reviewer_runs = %v, want %d entries", row["reviewer_runs"], h.cfg.ReviewerRuns)
	}
	for _, entry := range runs {
		run, _ := entry.(map[string]any)
		if ms, _ := run["elapsed_ms"].(float64); run["outcome"] != "ok" || ms < 40 {
			t.Errorf("run = %v, want outcome ok and at least 40 ms", run)
		}
	}
	if ms, _ := row["review_elapsed_ms"].(float64); ms < 40 {
		t.Errorf("review_elapsed_ms = %v, want at least 40", row["review_elapsed_ms"])
	}
}

// TestReviewRowCarriesTheBlockLimit: a review row records the limit in force for
// its round, on a blocking round and on the final review after the limit.
func TestReviewRowCarriesTheBlockLimit(t *testing.T) {
	h := newHarness(t, findingReply(oneFinding))
	h.cfg.MaxFirings, h.cfg.FinalReview = 1, true
	if d := h.handle(); d.Kind != Deny {
		t.Fatalf("round 1 Kind = %v, want Deny", d.Kind)
	}
	if got, _ := h.lastRow()["max_firings"].(float64); got != 1 {
		t.Errorf("blocking row max_firings = %v, want 1", h.lastRow()["max_firings"])
	}
	writeFileAt(t, h.repo, "a.py", lines(121)+"fix\n")
	gitCmd(t, h.repo, "add", "-A")
	d := h.handle()
	if d.Kind != ContextOnly {
		t.Fatalf("final review Kind = %v, want ContextOnly", d.Kind)
	}
	if !strings.Contains(d.SystemMessage, "its limit of 1 blocking round.") {
		t.Errorf("operator line = %q, want the limit as 1 blocking round", d.SystemMessage)
	}
	row := h.lastRow()
	if got, _ := row["max_firings"].(float64); row["phase"] != "cap" || got != 1 {
		t.Errorf("final row phase %v max_firings %v, want cap and 1", row["phase"], row["max_firings"])
	}
}

// A diff that is not UTF-8 grows when its bytes are replaced, so the reviewer's limit
// must hold for the prompt that goes out.
func TestAReplacedPromptStaysUnderTheReviewersLimit(t *testing.T) {
	h := newHarness(t, findingReply("NO FINDINGS"))
	h.repo = buildRepo(t, map[string]string{"a.py": lines(400), "b.py": strings.Repeat("x = 1 # caf\xe9\n", 1000)})
	h.handle()
	whole := h.firstPrompt()
	// Each replaced byte adds two, so the unreplaced prompt is under this limit.
	limited := &limitStub{stubReviewer: stubReviewer{replies: h.reviewer.replies},
		limit: len(strings.ToValidUTF8(whole, "\uFFFD")) - 1000}
	h.cfg.StateDir = t.TempDir()
	h.handleWith(limited)
	if prompt := strings.ToValidUTF8(limited.prompts[0], "\uFFFD"); len(prompt) > limited.limit {
		t.Errorf("the prompt is %d bytes once replaced, over the limit of %d", len(prompt), limited.limit)
	}
}

// Two diffs that differ in one byte that is not UTF-8 read the same to a reviewer, and
// each is still its own change: the second is reviewed, and the saved diff keeps the byte.
//
// pins existing behaviour
func TestALatin1DiffKeepsItsIdentity(t *testing.T) {
	h := newHarness(t, findingReply("NO FINDINGS"))
	h.cfg.ReviewerRuns = 1
	for i, text := range []string{"x = 1 # \xe9", "x = 1 # \xe8"} {
		editAndStage(t, h, text)
		h.handle()
		if len(h.reviewer.prompts) != i+1 {
			t.Fatalf("%q: %d reviews, want %d", text, len(h.reviewer.prompts), i+1)
		}
		name, _ := h.lastRow()["diff_file"].(string)
		saved, err := os.ReadFile(filepath.Join(h.cfg.DiffDir(), name))
		if err != nil || !strings.Contains(string(saved), text) {
			t.Errorf("the saved diff lacks %q (%v)", text, err)
		}
	}
}
