package evidence

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/steer-sh/steer-cli/internal/adjudication"
	"github.com/steer-sh/steer-cli/internal/branchreview"
	"github.com/steer-sh/steer-cli/internal/checks"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/gate"
	"github.com/steer-sh/steer-cli/internal/gate/mine"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

// A failed execution is Blocked only when its own oracle run blocked the turn.
func TestAFailedExecutionIsBlockedOnlyUnderABlockingRun(t *testing.T) {
	at := time.Unix(3000, 0)
	live := checks.LiveEvidence{
		Executions: []checks.Execution{
			{RunID: "r-block", CheckID: "a", Outcome: checks.OutcomeFailed, Started: at},
			{RunID: "r-block", CheckID: "b", Outcome: checks.OutcomeNotExecuted, Started: at},
			{RunID: "r-yield", CheckID: "a", Outcome: checks.OutcomeFailed, Started: at},
			{CheckID: "a", Outcome: checks.OutcomeFailed, Started: at},
		},
		Runs: []checks.OracleRun{
			{RunID: "r-block", Disposition: checks.DispositionBlock},
			{RunID: "r-yield", Disposition: checks.DispositionYield},
		},
	}
	runs := checkRunsOf(live, nil)
	if len(runs) != 4 {
		t.Fatalf("got %d runs, want 4", len(runs))
	}
	want := []bool{true, false, false, false}
	for i, r := range runs {
		if r.Blocked != want[i] {
			t.Errorf("run %d (%s under %q) blocked = %t, want %t", i, r.Outcome, live.Executions[i].RunID, r.Blocked, want[i])
		}
	}
	if runs[0].TS != 3000 {
		t.Errorf("TS = %v, want the start time in unix seconds", runs[0].TS)
	}
}

func binding(tested bool) *claude.FixtureBinding {
	return &claude.FixtureBinding{
		Digest: "f", Cases: 11, Tested: tested, HookDigest: "h",
		MasterDigest: "m", RuleHash: "r", VerifiedAt: "2026-09-18T00:00:00Z", Shadowed: 2,
	}
}

// A manifest keeps the digests of a run whose outcome it no longer holds, so a
// cleared pass reads as no retained pass and never as a comparison.
func TestAClearedPassReadsAsNone(t *testing.T) {
	got := receiptOf(&claude.FixtureSnapshot{Binding: binding(false)})
	if got.State != mine.FixtureNone {
		t.Errorf("state = %q, want %q", got.State, mine.FixtureNone)
	}
	if got.Cases != nil || got.Shadowed != nil || got.VerifiedAt != "" {
		t.Errorf("a state with no retained pass carried its metadata: %+v", got)
	}
}

// A component this machine could not read is reported beside the ones that moved,
// with the reason, so a token never implies that changed bytes were observed.
func TestAnUnreadableComponentIsStaleWithItsReason(t *testing.T) {
	got := receiptOf(&claude.FixtureSnapshot{
		Binding:     binding(true),
		Changed:     []string{claude.FixtureComponentHook},
		Unavailable: []string{claude.FixtureComponentFixtures},
		Reason:      "the stored fixtures are no longer in the store",
	})
	if got.State != mine.FixtureStale {
		t.Fatalf("state = %q, want %q", got.State, mine.FixtureStale)
	}
	if len(got.Changed) != 2 || got.Changed[0] != claude.FixtureComponentHook ||
		got.Changed[1] != claude.FixtureComponentFixtures {
		t.Errorf("changed = %v, want the moved component then the unreadable one", got.Changed)
	}
	if got.Reason == "" {
		t.Error("a stale reading with an unreadable component carries no reason")
	}
	if got.Cases == nil || *got.Cases != 11 || got.Shadowed == nil || *got.Shadowed != 2 {
		t.Errorf("a stale reading dropped the retained pass's metadata: %+v", got)
	}
}

// A pass that named no master validates the guard under no master, so it cannot be
// read as current however well the other three components match.
func TestAPassWithNoMasterIdentityIsUnavailable(t *testing.T) {
	got := receiptOf(&claude.FixtureSnapshot{Binding: binding(true), NoMasterIdentity: true})
	if got.State != mine.FixtureUnavailable {
		t.Errorf("state = %q, want %q", got.State, mine.FixtureUnavailable)
	}
	if got.Reason == "" {
		t.Error("the missing master identity is unexplained")
	}
}

func TestAMatchingSnapshotIsCurrent(t *testing.T) {
	got := receiptOf(&claude.FixtureSnapshot{Binding: binding(true)})
	if got.State != mine.FixtureCurrent || len(got.Changed) != 0 {
		t.Errorf("a matching snapshot read %+v, want current with nothing changed", got)
	}
}

// Gather resolves a store only for a key some record can be attributed to here: a
// project store read for a record frozen against another checkout would answer
// with a different guard's receipt.
func TestGatherResolvesNoStoreForAnUnattributableRecord(t *testing.T) {
	records := []mine.Record{
		{"tier": "guard", mine.HookIDKey: "alpha", mine.HookScopeKey: "project",
			mine.HookRepoKey: "/w/other", mine.HookHostKey: "here"},
		{"tier": "guard", mine.HookIDKey: "beta", mine.HookScopeKey: "global",
			mine.HookHostKey: "elsewhere"},
		{"tier": "guard", mine.HookIDKey: "gamma"},
	}
	if got := FixtureReceipts(records, "here", "/w/steer"); len(got) != 0 {
		t.Errorf("Gather read a store for a record it cannot attribute: %+v", got)
	}
}

// The recurrence counts drop an excluded row and keep a row nothing can name.
func TestWithoutExcludedDropsOnlyRetiredRows(t *testing.T) {
	firings := []mine.Firing{{HookID: "g", RowDigest: "ra"}, {HookID: "g", RowDigest: "rb"}, {HookID: "g"}}
	got := WithoutExcluded(firings, map[string]adjudication.Exclusion{"ra": {}, "": {}})
	if len(got) != 2 || got[0].RowDigest != "rb" || got[1].RowDigest != "" {
		t.Errorf("kept %+v, want rb and the unnamed row", got)
	}
}

// An excluded block's executions leave the observation stream; the other runs'
// executions, and executions under no run, stay.
func TestAnExcludedBlockLeavesTheObservations(t *testing.T) {
	at := time.Unix(3000, 0)
	live := checks.LiveEvidence{
		Executions: []checks.Execution{
			{RunID: "demo", CheckID: "a", Outcome: checks.OutcomeFailed, Started: at},
			{RunID: "real", CheckID: "a", Outcome: checks.OutcomeFailed, Started: at},
			{CheckID: "a", Outcome: checks.OutcomePassed, Started: at},
		},
		Runs: []checks.OracleRun{
			{RunID: "demo", Disposition: checks.DispositionBlock},
			{RunID: "real", Disposition: checks.DispositionBlock},
		},
	}
	runs := checkRunsOf(live, map[string]adjudication.Exclusion{"demo": {RunID: "demo"}, "": {}})
	if len(runs) != 2 || !runs[0].Blocked || runs[1].Outcome != checks.OutcomePassed {
		t.Errorf("runs = %+v; want the real block and the unowned execution", runs)
	}
}

// TestGatherScoresEachChainCorpusAsScoreDoes checks that a record scored through
// Gather and ScoreWith counts the corpus steer fix score counts it over: the branch
// reviews for a branch-findings record and the commit chains for a review-findings
// record, when one finding text recurs in both.
func TestGatherScoresEachChainCorpusAsScoreDoes(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	concern := func(text string) []any { return []any{map[string]any{"concern": text, "verdict": "ACCEPTED"}} }
	var commit []any
	for i, text := range []string{"the commit leaks a handle", "an unrelated nit", "another nit"} {
		ts := 1000 + i*100
		commit = append(commit,
			map[string]any{"ts": ts, "phase": "deny", "firing": 1, "files": 1},
			map[string]any{"ts": ts + 1, "phase": "retry", "firing": 1, "files": 1,
				"concerns": concern(text), "ledger_join": "round", "session_id": "s1"})
	}
	writeLines(t, filepath.Join(dir, "adjudication.test.jsonl"), commit...)
	branch := filepath.Join(dir, branchreview.Component)
	review := func(ts int, id, phase string) map[string]any {
		return map[string]any{"ts": ts, "review_id": id, "phase": phase, "host": "h1",
			"channel": gate.ChannelBranch, "repo": "/r/app", "files": 2, "findings_unparsed": 0}
	}
	writeLines(t, filepath.Join(branch, "reviews.h1.jsonl"),
		review(5000, "b1", branchreview.PhaseFindings), review(5200, "b2", branchreview.PhaseClean))
	writeLines(t, filepath.Join(branch, "rulings.h1.jsonl"), branchreview.Receipt{TS: 5100, ReviewID: "b1",
		Host: "h1", Harness: "codex", Rulings: []branchreview.Ruling{{RulingInput: branchreview.RulingInput{
			Index: 1, Verdict: "ACCEPTED", Resolution: "done"}, Claim: "the branch leaks a handle"}}})
	record := func(corpus, unit string) map[string]any {
		return map[string]any{"id": corpus, "match": "leaks a handle", "kind": "defect", "status": "active",
			"tier": "instruction", "corpus": corpus, "unit": unit, "installed_ts": 9000,
			"scope": map[string]any{"version": mine.ScopeVersionV1, "all": true}}
	}
	writeLines(t, mine.InterventionsPath(dir),
		record(mine.CorpusReviewFindings, mine.UnitChain), record(mine.CorpusBranchFindings, mine.UnitBranch))

	ev := Gather(Options{GateStateDir: dir})
	records, err := mine.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{mine.CorpusReviewFindings: "1/3", mine.CorpusBranchFindings: "1/2"}
	for _, r := range records {
		id := r["id"].(string)
		var buf strings.Builder
		if err := mine.Score(&buf, dir, mine.ScoreOpts{ID: id, JSON: true}); err != nil {
			t.Fatal(err)
		}
		var scored []map[string]any
		if err := json.Unmarshal([]byte(buf.String()), &scored); err != nil || len(scored) != 1 {
			t.Fatalf("%s: score JSON %q: %v", id, buf.String(), err)
		}
		row, err := mine.ScoreWith(r, ev)
		if err != nil {
			t.Fatal(err)
		}
		var gathered map[string]any
		if err := json.Unmarshal([]byte(jsonOf(t, row)), &gathered); err != nil {
			t.Fatal(err)
		}
		before := gathered["before"].(map[string]any)
		if got := fmt.Sprintf("%v/%v", before["hits"], before["chains"]); got != want[id] {
			t.Errorf("%s: Gather and ScoreWith count %s; want %s", id, got, want[id])
		}
		for _, key := range []string{"before", "after", "before_coverage", "after_coverage"} {
			if a, b := jsonOf(t, scored[0][key]), jsonOf(t, gathered[key]); a != b {
				t.Errorf("%s: %s is %s through Score and %s through Gather", id, key, a, b)
			}
		}
	}
}

// writeLines writes rows as one JSONL file at path.
func writeLines(t *testing.T, path string, rows ...any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var data []byte
	for _, r := range rows {
		data = append(append(data, jsonOf(t, r)...), '\n')
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
