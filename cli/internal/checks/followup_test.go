package checks

import (
	"testing"
	"time"
)

func at(minute int) time.Time { return time.Date(2026, 9, 21, 2, minute, 0, 0, time.UTC) }

func stopRun(id, session, disposition, tree string, minute int) OracleRun {
	return OracleRun{RunID: id, Source: SourceStop, Harness: "codex", Session: session, Outcome: OutcomeFailed,
		Disposition: disposition, Tree: tree, Started: at(minute), Finished: at(minute).Add(time.Second)}
}

func execution(run, check, outcome, digest string, minute int) Execution {
	return Execution{RunID: run, CheckID: check, Outcome: outcome, DetectorDigest: digest, Started: at(minute)}
}

// The one real block's shape: the session never stopped again, another
// session's run passed next with the detector unchanged, and the block's row
// predates the tree field. The follow-up says so instead of reading a fix.
func TestFollowupOfABlockTheSessionNeverResumed(t *testing.T) {
	block := stopRun("b", "s1", DispositionBlock, "", 46)
	refused := OracleRun{RunID: "c", Source: SourceStop, Outcome: OutcomeNotExecuted, ConcurrentWith: "x", Started: at(47)}
	other := stopRun("o", "s2", DispositionAllow, "t9", 49)
	other.Outcome = OutcomePassed
	got := blockFollowups([]OracleRun{block, refused, other}, []Execution{
		execution("b", "go", OutcomeFailed, "d1", 46),
		execution("b", "revert-test", OutcomeNotExecuted, "r1", 46),
		execution("b", "fmt", OutcomePassed, "f1", 46),
		execution("b", "cached", OutcomePassedCached, "c1", 46),
		execution("o", "revert-test", OutcomePassed, "r1", 49),
	})
	if len(got) != 1 {
		t.Fatalf("followups %d; want 1", len(got))
	}
	f := got[0]
	if f.NextStop != nil || f.SessionTree != FollowUnknown {
		t.Errorf("next stop %+v, tree %s; want none and unknown", f.NextStop, f.SessionTree)
	}
	if f.NextRun == nil || f.NextRun.RunID != "o" {
		t.Errorf("next run %+v; want the executed run o, not the refused one", f.NextRun)
	}
	if len(f.Checks) != 2 || f.Checks[0].Blocked.CheckID != "go" || f.Checks[1].Blocked.CheckID != "revert-test" {
		t.Fatalf("checks %+v; want go and revert-test, not the passing fmt or the cached pass", f.Checks)
	}
	if c := f.Checks[0]; c.Next != nil || c.Detector != FollowUnknown {
		t.Errorf("go followup %+v; want no later result", c)
	}
	if c := f.Checks[1]; c.NextPass == nil || c.NextPass.RunID != "o" || c.Detector != FollowUnchanged {
		t.Errorf("revert-test followup %+v; want an unchanged detector at run o's pass", c)
	}
}

// A session that edits and passes shows a changed tree; a check that failed
// again before it passed keeps the failure as its next result and compares
// the detector at the pass.
func TestFollowupOfABlockTheSessionFixed(t *testing.T) {
	block := stopRun("b", "s1", DispositionBlock, "t1", 10)
	yield := stopRun("y", "s1", DispositionYield, "t1", 12)
	fixed := stopRun("f", "s1", DispositionAllow, "t2", 14)
	fixed.Outcome = OutcomePassed
	runs := []OracleRun{block, yield, fixed}
	execs := []Execution{
		execution("b", "a", OutcomeFailed, "d1", 10),
		execution("y", "a", OutcomeFailed, "d1", 12),
		execution("f", "a", OutcomePassed, "d2", 14),
	}
	got := blockFollowups(runs, execs)
	if len(got) != 1 {
		t.Fatalf("followups %d; want 1, a yield is no block", len(got))
	}
	f := got[0]
	if f.NextStop == nil || f.NextStop.RunID != "y" || f.SessionTree != FollowUnchanged {
		t.Errorf("next stop %+v tree %s; want the yield on an unchanged tree", f.NextStop, f.SessionTree)
	}
	c := f.Checks[0]
	if c.Next == nil || c.Next.RunID != "y" || c.NextPass == nil || c.NextPass.RunID != "f" || c.Detector != FollowChanged {
		t.Errorf("check followup %+v; want next y, pass f, detector changed", c)
	}

	block.Tree, runs[0] = "t1", block
	runs[1] = fixed
	if f := blockFollowups(runs[:2], execs)[0]; f.SessionTree != FollowChanged {
		t.Errorf("tree %s; want changed when the next stop judged t2", f.SessionTree)
	}
}

// Two repositories' records share one live read. A block's next run is its own
// repository's, even when another repository ran check.sh in between.
func TestLiveFollowupsKeepEachRepositoryApart(t *testing.T) {
	block := stopRun("b", "s1", DispositionBlock, "t1", 10)
	block.Repo = "/a"
	elsewhere := stopRun("x", "s9", DispositionAllow, "u1", 11)
	elsewhere.Repo, elsewhere.Outcome = "/b", OutcomePassed
	later := stopRun("l", "s2", DispositionAllow, "t2", 12)
	later.Repo, later.Outcome = "/a", OutcomePassed
	blocked := execution("b", "go", OutcomeFailed, "d1", 10)
	blocked.Repo = "/a"
	otherGo := execution("x", "go", OutcomePassed, "d9", 11)
	otherGo.Repo = "/b"
	got := LiveBlockFollowups(LiveEvidence{
		Runs:       []OracleRun{block, elsewhere, later},
		Executions: []Execution{blocked, otherGo},
	})
	if len(got) != 1 {
		t.Fatalf("followups %d; want 1", len(got))
	}
	if got[0].NextRun == nil || got[0].NextRun.RunID != "l" {
		t.Errorf("next run %+v; want run l of the same repository", got[0].NextRun)
	}
	if c := got[0].Checks; len(c) != 1 || c[0].Next != nil {
		t.Errorf("check followups %+v; want go with no later result in /a", c)
	}
}

// A check the session's next Stop no longer declares was removed before the
// session stopped again, also when no check is left declared.
func TestFollowupNamesACheckRemovedBeforeTheNextStop(t *testing.T) {
	block := stopRun("b", "s1", DispositionBlock, "t1", 10)
	block.Declared = []string{"go", "fmt"}
	next := stopRun("n", "s1", DispositionAllow, "t2", 12)
	next.Outcome = OutcomePassed
	next.Declared = []string{"fmt"}
	executions := []Execution{
		execution("b", "go", OutcomeFailed, "d1", 10),
		execution("b", "fmt", OutcomeFailed, "f1", 10),
	}

	got := blockFollowups([]OracleRun{block, next}, executions)
	if len(got) != 1 || len(got[0].Checks) != 2 {
		t.Fatalf("followups %+v; want one block following two checks", got)
	}
	if c := got[0].Checks[0]; !c.Undeclared {
		t.Errorf("go followup %+v; want it undeclared at the next Stop", c)
	}
	if c := got[0].Checks[1]; c.Undeclared {
		t.Errorf("fmt followup %+v; want it still declared", c)
	}

	next.Declared = nil
	got = blockFollowups([]OracleRun{block, next}, executions)
	if c := got[0].Checks[1]; !c.Undeclared {
		t.Errorf("fmt followup %+v; want it undeclared once no check is declared", c)
	}
}

// A block with no session ID has no next Stop of its own session: a later
// Stop run that also lacks one belongs to no known session, so it neither
// compares trees nor makes a check undeclared.
func TestFollowupOfABlockWithNoSessionHasNoNextStop(t *testing.T) {
	block := stopRun("b", "", DispositionBlock, "t1", 10)
	block.Declared = []string{"go"}
	later := stopRun("l", "", DispositionAllow, "t1", 12)
	later.Outcome = OutcomePassed
	got := blockFollowups([]OracleRun{block, later}, []Execution{execution("b", "go", OutcomeFailed, "d1", 10)})
	if len(got) != 1 || len(got[0].Checks) != 1 {
		t.Fatalf("followups %+v; want one block following one check", got)
	}
	f := got[0]
	if f.NextStop != nil || f.SessionTree != FollowUnknown {
		t.Errorf("next stop %+v, tree %s; want none and unknown", f.NextStop, f.SessionTree)
	}
	if f.Checks[0].Undeclared {
		t.Errorf("go followup %+v; want it not undeclared without a next Stop", f.Checks[0])
	}
	if f.NextRun == nil || f.NextRun.RunID != "l" {
		t.Errorf("next run %+v; want run l from any source", f.NextRun)
	}
}
