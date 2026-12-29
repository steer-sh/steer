package gate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

const twoFindings = "[1] SEVERITY: BLOCKING\n    FILE: a.py\n    CLAIM: alpha is wrong.\n    FAILS WHEN: y.\n\n" +
	"[2] SEVERITY: SUBSTANTIVE\n    FILE: a.py\n    CLAIM: beta is wrong.\n    FAILS WHEN: z.\n\n" +
	"[3] SEVERITY: NITPICK\n    FILE: a.py\n    CLAIM: gamma.\n    FAILS WHEN: never.\n"

// rulingReviewer answers each kind of prompt from its own field and counts them.
type rulingReviewer struct {
	mu                         sync.Mutex
	review, dispute, fixed     string
	reviews, disputes, repairs []string
	onReview                   func()
}

func (r *rulingReviewer) Name() string       { return "stub" }
func (r *rulingReviewer) ModelLabel() string { return "stub-model" }
func (r *rulingReviewer) Review(_ context.Context, prompt, _ string) RawRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case strings.Contains(prompt, "The author's refusal:"):
		r.disputes = append(r.disputes, prompt)
		return findingReply(r.dispute)
	case strings.Contains(prompt, "the author then changed the code"):
		r.repairs = append(r.repairs, prompt)
		return findingReply(r.fixed)
	}
	r.reviews = append(r.reviews, prompt)
	if r.onReview != nil {
		r.onReview()
	}
	return findingReply(r.review)
}

func decidesHarness(t *testing.T) (*harness, *rulingReviewer) {
	t.Helper()
	h := newHarness(t)
	h.cfg.FinalSay, h.cfg.ReviewerRuns = FinalSayReviewer, 1
	editAndStage(t, h, "first")
	return h, &rulingReviewer{review: twoFindings, dispute: "Because.\n\nDECISION: withdrawn\nR1-1: DECISION: withdrawn\nR1-2: DECISION: withdrawn"}
}

func editAndStage(t *testing.T, h *harness, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.repo, "a.py"), []byte(lines(120)+text+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, h.repo, "add", "a.py")
}

func (h *harness) chainState() ChainState {
	return NewChain(h.cfg, ChainKey{Actor: "session-1", Repo: h.repo}).Load()
}

func refuse(t *testing.T, h *harness, reason string, ids ...string) {
	t.Helper()
	if _, err := Refuse(h.cfg, h.chainState().ChainID, ids, reason); err != nil {
		t.Fatal(err)
	}
}

// TestReviewerDecidesNamesEachFinding: the deny marks each finding with its chain ID,
// names the refuse command, and only BLOCKING and SUBSTANTIVE findings need an answer.
func TestReviewerDecidesNamesEachFinding(t *testing.T) {
	h, r := decidesHarness(t)
	d := h.handleWith(r)
	state := h.chainState()
	if d.Kind != Deny || strings.Join(findingIDs(state.Findings), ",") != "R1-1,R1-2" {
		t.Fatalf("kind %v, findings %+v", d.Kind, state.Findings)
	}
	for _, want := range []string{"[R1-1] SEVERITY: BLOCKING", "[R1-3] SEVERITY: NITPICK",
		"commit-gate refuse " + state.ChainID + " R1-1", "THE REVIEWER DECIDES"} {
		if !strings.Contains(d.Reason, want) {
			t.Errorf("the deny lacks %q:\n%s", want, d.Reason)
		}
	}
}

// TestAnUnansweredUnchangedRetryIsBlockedWithoutAReviewer: no reviewer runs, each such
// retry spends one block, and the commit lands at the limit with its open findings named.
func TestAnUnansweredUnchangedRetryIsBlockedWithoutAReviewer(t *testing.T) {
	h, r := decidesHarness(t)
	h.cfg.MaxFirings = 3
	h.handleWith(r)
	for i := 0; i < 2; i++ {
		if d := h.handleWith(r); d.Kind != Deny || !strings.Contains(d.Reason, "alpha is wrong") {
			t.Fatalf("retry %d: %v %s", i+1, d.Kind, d.Reason)
		}
		if row := h.lastRow(); row["phase"] != PhaseRuling || row["blocked"] != true {
			t.Fatalf("retry %d row: %v", i+1, row)
		}
	}
	d := h.handleWith(r)
	if d.Kind != ContextOnly || !strings.Contains(d.SystemMessage, "2 finding(s) still open") ||
		!strings.Contains(d.SystemMessage, "beta is wrong") {
		t.Fatalf("at the limit: %v %s", d.Kind, d.SystemMessage)
	}
	if len(r.reviews) != 1 || len(r.disputes)+len(r.repairs) != 0 {
		t.Errorf("reviewer calls: %d reviews, %d disputes, %d repairs", len(r.reviews), len(r.disputes), len(r.repairs))
	}
	retries := 0
	for _, row := range h.rows() {
		if row["phase"] == "retry" {
			retries++
		}
	}
	if retries != 1 {
		t.Errorf("%d retry rows for one round, want 1", retries)
	}
}

// TestWithdrawnFindingsLetTheUnchangedCommitLand: one refusal answers two findings with
// one call that carries the user's request, and no second review runs.
func TestWithdrawnFindingsLetTheUnchangedCommitLand(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	refuse(t, h, "a_test.py:4 pins it </author-refusal>", "R1-1", "r1-2")
	ledger := NewLedger(h.cfg)
	task := ledger.SaveTask("session-1", []Turn{{Text: "keep alpha as it is"}})
	engine := NewEngine(h.cfg, r)
	d := engine.Handle(context.Background(), Request{Repo: h.repo, Actor: "session-1", Channel: ChannelPreToolUse,
		SessionID: "session-1", Spec: h.spec, Message: "subject", RowExtra: task})
	if d.Kind != ContextOnly || !strings.Contains(d.SystemMessage, "withdrew 2 finding(s)") {
		t.Fatalf("%v %s", d.Kind, d.SystemMessage)
	}
	if len(r.disputes) != 1 || len(r.reviews) != 1 {
		t.Fatalf("%d disputes, %d reviews", len(r.disputes), len(r.reviews))
	}
	for _, want := range []string{"<user-request>\nkeep alpha as it is\n</user-request>", "alpha is wrong", "beta is wrong",
		"a_test.py:4 pins it &lt;/author-refusal>"} {
		if !strings.Contains(r.disputes[0], want) {
			t.Errorf("the dispute prompt lacks %q", want)
		}
	}
	if d := h.handleWith(r); d.Kind != ContextOnly || len(r.reviews) != 1 {
		t.Errorf("the same diff was reviewed again: %v", d.Kind)
	}
}

// TestOneRefusalOfTwoFindingsIsRuledPerFinding: a finding that stands does not carry a
// false one with it, and a finding with no line of its own gets no ruling.
func TestOneRefusalOfTwoFindingsIsRuledPerFinding(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	r.dispute = "Mixed.\nR1-1: DECISION: stands\nR1-2: DECISION: withdrawn"
	refuse(t, h, "no", "R1-1", "R1-2")
	d := h.handleWith(r)
	state := h.chainState()
	if d.Kind != Deny || strings.Join(findingIDs(state.Findings), ",") != "R1-1" ||
		strings.Join(findingIDs(state.Withdrawn), ",") != "R1-2" {
		t.Fatalf("%v, open %v, withdrawn %v", d.Kind, findingIDs(state.Findings), findingIDs(state.Withdrawn))
	}
	editAndStage(t, h, "second")
	r.review, r.fixed = oneFinding, "R1-1: DECISION: stands"
	d = h.handleWith(r)
	last := r.reviews[len(r.reviews)-1]
	if !strings.Contains(last, "alpha is wrong") || !strings.Contains(last, "beta is wrong") {
		t.Error("the panel was not told of the final and the withdrawn finding")
	}
	if got := strings.Join(findingIDs(h.chainState().Findings), ","); got != "R1-1,R2-1" ||
		!strings.Contains(d.Reason, "block 3 of at most") {
		t.Errorf("open %s:\n%s", got, d.Reason)
	}
}

// TestAnUpheldFindingIsFinal: it keeps blocking, and a second refusal is an error.
func TestAnUpheldFindingIsFinal(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	r.dispute = "a.py:3 shows it.\n**DECISION: stands**"
	refuse(t, h, "no", "R1-1")
	d := h.handleWith(r)
	if d.Kind != Deny || !strings.Contains(d.Reason, "R1-1 STANDS and is now FINAL.\nThe reviewer's reason: a.py:3 shows it.") {
		t.Fatalf("%v %s", d.Kind, d.Reason)
	}
	if _, err := Refuse(h.cfg, h.chainState().ChainID, []string{"R1-1"}, "again"); err == nil ||
		!strings.Contains(err.Error(), "final") {
		t.Errorf("second refusal: %v", err)
	}
	if left, err := Refuse(h.cfg, h.chainState().ChainID, []string{"R1-2"}, "no"); err != nil || len(left) != 1 {
		t.Errorf("left %v, err %v", left, err)
	}
}

// TestAChangedRetryKeepsTheFindingsThatStand: a clean new review does not release a
// commit whose earlier finding is not fixed, and new findings take the new round's IDs.
func TestAChangedRetryKeepsTheFindingsThatStand(t *testing.T) {
	h, r := decidesHarness(t)
	h.cfg.MaxFirings = 4
	h.handleWith(r)
	editAndStage(t, h, "second")
	r.review, r.fixed = "NO FINDINGS", "R1-1: DECISION: fixed\nR1-2: DECISION: stands"
	d := h.handleWith(r)
	if got := strings.Join(findingIDs(h.chainState().Findings), ","); d.Kind != Deny || got != "R1-2" {
		t.Fatalf("%v, open %s", d.Kind, got)
	}
	editAndStage(t, h, "third")
	r.review, r.fixed = oneFinding, "R1-2: DECISION: fixed"
	h.handleWith(r)
	if got := strings.Join(findingIDs(h.chainState().Findings), ","); got != "R3-1" {
		t.Fatalf("open %s", got)
	}
	editAndStage(t, h, "fourth")
	r.review, r.fixed = "NO FINDINGS", "R3-1: DECISION: fixed"
	if d := h.handleWith(r); d.Kind != Allow {
		t.Fatalf("%v %s", d.Kind, d.Reason)
	}
}

// TestARefusedFindingIsNamedToThePanelBesideIt: the panel is told not to raise it again.
func TestARefusedFindingIsNamedToThePanelBesideIt(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	refuse(t, h, "pinned", "R1-1")
	editAndStage(t, h, "second")
	r.review, r.fixed = "NO FINDINGS", "R1-2: DECISION: fixed"
	if d := h.handleWith(r); d.Kind != Allow {
		t.Fatalf("%v %s", d.Kind, d.Reason)
	}
	last := r.reviews[len(r.reviews)-1]
	if !strings.Contains(last, "<settled-findings>") || !strings.Contains(last, "alpha is wrong") ||
		strings.Contains(last, "beta is wrong") {
		t.Errorf("the panel prompt names the wrong settled findings")
	}
}

// TestARulingThatNeverComesStopsBlocking: a reviewer with no decision fails open, and
// the operator is told.
func TestARulingThatNeverComesStopsBlocking(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	r.dispute = "I cannot say."
	refuse(t, h, "no", "R1-1", "R1-2")
	d := h.handleWith(r)
	if d.Kind != ContextOnly || !strings.Contains(d.SystemMessage, "no ruling on 2 finding(s)") {
		t.Fatalf("%v %s", d.Kind, d.SystemMessage)
	}
}

// TestAuthorDecidesKeepsNoFindings: the default writes the state it always wrote.
func TestAuthorDecidesKeepsNoFindings(t *testing.T) {
	h, r := decidesHarness(t)
	h.cfg.FinalSay = FinalSayAuthor
	h.handleWith(r)
	if s := h.chainState(); len(s.Findings) != 0 {
		t.Fatalf("findings %+v", s.Findings)
	}
	if d := h.handleWith(r); d.Kind != ContextOnly {
		t.Fatalf("an unchanged retry: %v", d.Kind)
	}
}

// TestAPanelThatNeverAnswersLeavesTheDiffUnread: an open finding blocks it, and the
// same diff is reviewed on the next retry instead of landing on a withdrawn refusal.
func TestAPanelThatNeverAnswersLeavesTheDiffUnread(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	editAndStage(t, h, "second")
	r.review, r.fixed = "", "R1-1: DECISION: fixed\nR1-2: DECISION: stands"
	d := h.handleWith(r)
	if d.Kind != Deny || !strings.Contains(d.Reason, "UNREVIEWED") || !strings.Contains(d.Reason, " R1-2 \"the evidence\"") {
		t.Fatalf("%v %s", d.Kind, d.Reason)
	}
	refuse(t, h, "pinned", "R1-2")
	r.review = "NO FINDINGS"
	reviews := len(r.reviews)
	d = h.handleWith(r)
	if d.Kind != Allow || len(r.reviews) != reviews+1 || len(r.repairs) != 1 || !strings.Contains(d.SystemMessage, "withdrew 1 finding(s)") {
		t.Fatalf("%v, %d new reviews: %s", d.Kind, len(r.reviews)-reviews, d.SystemMessage)
	}
}

// TestTheFinalReviewNamesTheLastReviewedRound: blocks without a review spend the limit
// and do not count as rounds.
func TestTheFinalReviewNamesTheLastReviewedRound(t *testing.T) {
	h, r := decidesHarness(t)
	h.cfg.MaxFirings, h.cfg.FinalReview = 2, true
	h.handleWith(r)
	h.handleWith(r)
	editAndStage(t, h, "second")
	r.fixed = "R1-1: DECISION: fixed\nR1-2: DECISION: stands"
	d := h.handleWith(r)
	if d.Kind != ContextOnly || !strings.Contains(d.Reason, "Round 1's fixes changed the diff") ||
		!strings.Contains(d.SystemMessage, "1 finding(s) still open") {
		t.Fatalf("%v %s\n%s", d.Kind, d.SystemMessage, d.Reason)
	}
}

// With the final review off, the rulings on the earlier findings still run at the
// limit, so the open ones are named, but no panel reviews the diff. Only a changed diff
// is called unreviewed; a new message on the reviewed diff is not.
func TestTheLimitWithNoFinalReviewStillRulesAndNamesOpenFindings(t *testing.T) {
	for _, tc := range []struct {
		name       string
		retry      func(h *harness)
		unreviewed bool
	}{
		{"changed diff", func(h *harness) { editAndStage(t, h, "second") }, true},
		{"new message alone", func(h *harness) { h.message = "another subject" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, r := decidesHarness(t)
			h.cfg.MaxFirings = 1
			h.handleWith(r)
			tc.retry(h)
			r.fixed = "R1-1: DECISION: fixed\nR1-2: DECISION: stands"
			d := h.handleWith(r)
			if d.Kind != ContextOnly || len(r.reviews) != 1 || len(r.repairs) != 1 {
				t.Fatalf("%v with %d panel and %d fixed calls, want one of each and no block", d.Kind, len(r.reviews), len(r.repairs))
			}
			if !strings.Contains(d.SystemMessage, "1 finding(s) still open") {
				t.Errorf("the open finding is not named: %q", d.SystemMessage)
			}
			if got := strings.Contains(d.SystemMessage, "NOT reviewed"); got != tc.unreviewed {
				t.Errorf("says NOT reviewed = %v, want %v: %q", got, tc.unreviewed, d.SystemMessage)
			}
		})
	}
}

// A held round no reviewer answered promises a review of the next retry only where one
// will run.
func TestAnUnreadRoundAtTheLimitPromisesNoReviewWithoutOne(t *testing.T) {
	for final, want := range map[bool]string{true: "The next retry is reviewed", false: "The next retry lands with no review."} {
		deny := buildDenyReviewer(0, "", rulings{}, nil, 1, 2, 2, "", "s", "id", "a reviewer", final)
		if !strings.Contains(deny, want) {
			t.Errorf("final_review %v: the deny lacks %q", final, want)
		}
	}
}

// TestARefusalReachedLateStaysOpen: a refusal no slot reaches in time neither lands the
// commit nor makes its finding final.
func TestARefusalReachedLateStaysOpen(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	refuse(t, h, "pinned", "R1-1", "R1-2")
	h.cfg.ReviewTimeout = 1
	d := h.handleWith(r)
	state := h.chainState()
	if d.Kind != Deny || len(state.Findings) != 2 || state.Findings[0].Final || len(r.disputes) != 0 {
		t.Fatalf("%v, %+v, %d disputes", d.Kind, state.Findings, len(r.disputes))
	}
}

// TestASkippedCommitKeepsTheBlockedRound: a prose commit in between neither lands the
// blocked change nor reopens a final finding.
func TestASkippedCommitKeepsTheBlockedRound(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	r.dispute = "R1-1: DECISION: stands\nR1-2: DECISION: stands"
	refuse(t, h, "no", "R1-1", "R1-2")
	h.handleWith(r)
	gitCmd(t, h.repo, "reset", "-q")
	if err := os.WriteFile(filepath.Join(h.repo, "notes.md"), []byte("text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, h.repo, "add", "notes.md")
	if d := h.handleWith(r); d.Kind != ContextOnly || !strings.Contains(d.SystemMessage, "still has 2 finding(s)") {
		t.Fatalf("%v %s", d.Kind, d.SystemMessage)
	}
	if s := h.chainState(); len(s.Findings) != 2 || !s.Findings[0].Final {
		t.Fatalf("the blocked round is gone: %+v", s)
	}
}

// TestAnInterruptedRetryForgetsNoFinding: the findings are on disk while the next review
// runs, and the round gets one retry row across both attempts.
func TestAnInterruptedRetryForgetsNoFinding(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	editAndStage(t, h, "second")
	var saved ChainState
	r.review, r.fixed = "NO FINDINGS", "R1-1: DECISION: fixed\nR1-2: DECISION: fixed"
	r.onReview = func() { saved = h.chainState() }
	h.handleWith(r)
	if len(saved.Findings) != 2 {
		t.Fatalf("during the review: %+v", saved)
	}
	if err := NewChain(h.cfg, ChainKey{Actor: "session-1", Repo: h.repo}).Save(saved); err != nil {
		t.Fatal(err)
	}
	h.handleWith(r)
	retries := 0
	for _, row := range h.rows() {
		if row["phase"] == "retry" {
			retries++
		}
	}
	if retries != 1 || h.chainState().AwaitingRetry {
		t.Errorf("%d retry rows, state %+v", retries, h.chainState())
	}
}

// TestOrdinaryCodeKeepsItsTagsInAReview: the ruling prompts' tags do not touch generics.
//
// pins existing behaviour
func TestOrdinaryCodeKeepsItsTagsInAReview(t *testing.T) {
	const code = "func a() Promise<Request> { return List<Finding> }"
	if got := NeutralizeTags(code); got != code {
		t.Errorf("NeutralizeTags changed ordinary code: %s", got)
	}
}

// TestANewMessageIsReviewedOnTheSameDiff: a finding about the commit message is fixed by
// a new message alone.
func TestANewMessageIsReviewedOnTheSameDiff(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	r.review, r.fixed = "NO FINDINGS", "R1-1: DECISION: fixed\nR1-2: DECISION: fixed"
	d := NewEngine(h.cfg, r).Handle(context.Background(), Request{Repo: h.repo, Actor: "session-1",
		Channel: ChannelPreToolUse, SessionID: "session-1", Spec: h.spec, Message: "a corrected message"})
	if d.Kind != Allow || len(r.repairs) != 1 {
		t.Fatalf("%v, %d fixed calls: %s", d.Kind, len(r.repairs), d.Reason)
	}
}

// TestARulingIsToldWhatIsNotStaged: a repair left out of the index is named to the
// reviewer that rules on it.
func TestARulingIsToldWhatIsNotStaged(t *testing.T) {
	h, r := decidesHarness(t)
	h.spec.StagedOnly = true
	h.handleWith(r)
	editAndStage(t, h, "second")
	if err := os.WriteFile(filepath.Join(h.repo, "a.py"), []byte("repaired = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.fixed = "R1-1: DECISION: stands\nR1-2: DECISION: stands"
	h.handleWith(r)
	if len(r.repairs) != 1 || !strings.Contains(r.repairs[0], "<"+unstagedTag+">") {
		t.Fatalf("%d fixed calls, or the note is missing", len(r.repairs))
	}
}

// TestAFindingWithNoRulingOfItsOwnStaysOpen: one bare decision does not settle two
// findings, and a finding the fixed reply leaves out keeps blocking.
func TestAFindingWithNoRulingOfItsOwnStaysOpen(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	r.dispute = "One is false.\nDECISION: withdrawn"
	refuse(t, h, "no", "R1-1", "R1-2")
	if d := h.handleWith(r); d.Kind != Deny || len(h.chainState().Findings) != 2 || h.chainState().Findings[0].Final {
		t.Fatalf("after a bare decision: %v %+v", d.Kind, h.chainState().Findings)
	}
	editAndStage(t, h, "second")
	r.review, r.fixed = "NO FINDINGS", "R1-1: DECISION: fixed"
	h.handleWith(r)
	if got := strings.Join(findingIDs(h.chainState().Findings), ","); got != "R1-2" {
		t.Fatalf("open %s", got)
	}
}

// TestABlockedRoundWithFindingsOutlivesStaleAfter: a long repair keeps its chain, and an
// expired chain takes no refusal.
func TestABlockedRoundWithFindingsOutlivesStaleAfter(t *testing.T) {
	h, r := decidesHarness(t)
	h.handleWith(r)
	chain := NewChain(h.cfg, ChainKey{Actor: "session-1", Repo: h.repo})
	state := chain.Load()
	state.TS -= int64((h.cfg.StaleAfter + openFindingsLife/2).Seconds())
	if !chain.Pending(state) {
		t.Error("the chain expired during a repair")
	}
	atLimit := state
	atLimit.Holds = h.cfg.MaxFirings - 1
	if chain.Pending(atLimit) {
		t.Error("a chain at the block limit outlived StaleAfter")
	}
	state.TS -= int64(openFindingsLife.Seconds())
	if err := chain.Save(state); err != nil {
		t.Fatal(err)
	}
	if _, err := Refuse(h.cfg, state.ChainID, []string{"R1-1"}, "no"); err == nil {
		t.Error("an expired chain took a refusal")
	}
}

// TestAFindingKeepsItsRule: the rule a finding names reaches the ruling.
func TestAFindingKeepsItsRule(t *testing.T) {
	h, r := decidesHarness(t)
	r.review = strings.TrimRight(oneFinding, "\n") + "\n    RULE: project:py\n"
	h.handleWith(r)
	refuse(t, h, "no", "R1-1")
	h.handleWith(r)
	if len(r.disputes) != 1 || !strings.Contains(r.disputes[0], "RULE: project:py") {
		t.Fatalf("%d disputes, or the rule is missing", len(r.disputes))
	}
}

// TestADecisionLineMayGoOnAfterStands: a reason beside "stands" is accepted, and text
// beside "withdrawn" or "fixed" leaves the finding without a decision.
func TestADecisionLineMayGoOnAfterStands(t *testing.T) {
	for line, want := range map[string]string{
		"DECISION: stands (a.py:3 still divides by zero)": VerdictStands,
		"__DECISION: stands__":                            VerdictStands,
		"DECISION: _withdrawn_":                           VerdictWithdrawn,
		"DECISION: withdrawn is wrong, it stands":         VerdictNone,
		"DECISION: standstill":                            VerdictNone,
	} {
		if got := disputeVerdict(line); got != want {
			t.Errorf("%s: %s, want %s", line, got, want)
		}
	}
	got := idVerdicts("R1-1: DECISION: stands, see a.py:3\n- **R1-2**: DECISION: **withdrawn**\n" +
		"R1-3: DECISION: fixed only for positive input\nR1-4: DECISION: <stands or withdrawn>")
	if len(got) != 2 || got["R1-1"] != VerdictStands || got["R1-2"] != VerdictWithdrawn {
		t.Errorf("several findings: %v", got)
	}

}

// TestARulingPromptIsValidUTF8: a ruling on a diff that is not UTF-8 reaches the reviewer
// as valid text.
func TestARulingPromptIsValidUTF8(t *testing.T) {
	h, r := decidesHarness(t)
	editAndStage(t, h, "x = 1 # \xe9")
	h.handleWith(r)
	refuse(t, h, "the premise is false", "R1-1", "R1-2")
	h.handleWith(r)
	if len(r.disputes) != 1 || !utf8.ValidString(r.disputes[0]) {
		t.Errorf("want one ruling prompt of valid UTF-8, got %q", r.disputes)
	}
}
