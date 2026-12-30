package mine

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/branchreview"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

// branchFindingsDir is findingsDir's corpus of one commit chain, plus one branch
// review at ts 5000 whose author accepted the finding text.
func branchFindingsDir(t *testing.T, records []Record, text string) string {
	t.Helper()
	dir := findingsDir(t, records, []map[string]any{c("a commit defect no class names")})
	branch := filepath.Join(dir, branchreview.Component)
	writeStream(t, filepath.Join(branch, "reviews.h1.jsonl"), branchRow(5000, "b1", branchreview.PhaseFindings))
	writeStream(t, filepath.Join(branch, "rulings.h1.jsonl"),
		receipt(5100, "b1", ruling(1, "ACCEPTED", "", "", text)))
	return dir
}

// installedAt is an active review class whose windows split at ts.
func installedAt(id, match string, ts int) Record {
	r := reviewRecord(id, match, "defect", "active")
	r["installed_ts"] = ts
	return r
}

// branchClass moves r into the branch-findings corpus.
func branchClass(r Record) Record {
	r["corpus"], r["unit"] = CorpusBranchFindings, UnitBranch
	return r
}

// scopedTo gives r a stored scope over the repositories repo matches.
func scopedTo(r Record, repo string) Record {
	r["scope"] = map[string]any{"version": ScopeVersionV1, "repo": repo}
	return r
}

// pathScoped gives r a stored scope over the changed paths path matches.
func pathScoped(r Record, path string) Record {
	r["scope"] = map[string]any{"version": ScopeVersionV1, "path": path}
	return r
}

// scopedLater gives r the scope a legacy record took at ts.
func scopedLater(r Record, ts int) Record {
	r["scope_set_ts"] = ts
	return scopedTo(r, "app")
}

// badScope gives r a stored scope of a version no binary reads.
func badScope(r Record) Record {
	r["scope"] = map[string]any{"version": 99, "all": true}
	return r
}

// TestUndecidedShowsABranchFindingUnderItsChannel checks that an undecided branch
// finding reaches the dump, labelled channel=branch in text and JSON, while the
// commit chain beside it carries no channel, and that a class's incidence in the
// header is read over the commit chains alone.
func TestUndecidedShowsABranchFindingUnderItsChannel(t *testing.T) {
	dir := branchFindingsDir(t, []Record{installedAt("other", "zzz", 4000)}, "the branch leaks a handle")
	out := findingsOut(t, dir, FindingsOpts{Kind: "accepted", Undecided: true})
	if !strings.Contains(out, "#     now 0/1 chains") {
		t.Errorf("a class's incidence counts commit chains alone:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "--- ") {
			continue
		}
		if branch := strings.Contains(line, "ts=5000"); branch != strings.HasSuffix(line, "  channel=branch") {
			t.Errorf("only the branch chain's header names its channel: %q", line)
		}
	}
	if !strings.Contains(out, "  [ACCEPTED] the branch leaks a handle") {
		t.Errorf("the undecided branch finding is shown:\n%s", out)
	}

	var doc struct {
		Chains []map[string]any `json:"chains"`
	}
	if err := json.Unmarshal([]byte(findingsOut(t, dir, FindingsOpts{Kind: "accepted", Undecided: true, JSON: true})), &doc); err != nil {
		t.Fatal(err)
	}
	channels := map[string]any{}
	for _, ch := range doc.Chains {
		channels[pyStr(ch["start_ts"])] = ch["channel"]
	}
	check(t, "JSON names the channel of the branch chain alone", channels,
		map[string]any{"1000.0": nil, "5000.0": ChannelBranch})
}

// TestUndecidedBranchFindingCoverage checks the branch rule of ChainCoverage in the
// dump: an active class hides a branch finding from before its split and shows one
// after it, marked with its id, even when another class covers it, only on a chain its
// scope holds; a rejected class hides it at any time.
func TestUndecidedBranchFindingCoverage(t *testing.T) {
	rejected := reviewRecord("noise", "handle", "defect", "rejected")
	rejected["rejected_ts"] = 1
	caught := "  [ACCEPTED] [caught-after=fix] the branch leaks a handle"
	for name, tc := range map[string]struct {
		records []Record
		want    string
	}{
		"an active class installed after the review covers it":   {[]Record{installedAt("fix", "handle", 9000)}, ""},
		"an active class installed before it shows it as caught": {[]Record{installedAt("fix", "handle", 4000)}, caught},
		"a later class covering it does not hide the catch": {
			[]Record{installedAt("fix", "handle", 4000), installedAt("late", "leaks", 9000)},
			"  [ACCEPTED] [caught-after=fix] [covered-by=late] the branch leaks a handle"},
		"a class scoped to another repository covers it":        {[]Record{scopedTo(installedAt("fix", "handle", 4000), "other")}, ""},
		"a class whose scope cannot decide the chain covers it": {[]Record{pathScoped(installedAt("fix", "handle", 4000), "src/")}, ""},
		"a class whose scope does not parse covers it":          {[]Record{badScope(installedAt("fix", "handle", 4000))}, ""},
		"a class scoped after the review covers it":             {[]Record{scopedLater(installedAt("fix", "handle", 4000), 9000)}, ""},
		"a class scoped to its repository shows it as caught":   {[]Record{scopedTo(installedAt("fix", "handle", 4000), "app")}, caught},
		"a rejected class covers it":                            {[]Record{rejected}, ""},
		"a branch class installed before it covers it":          {[]Record{branchClass(installedAt("fix", "handle", 4000))}, ""},
	} {
		out := findingsOut(t, branchFindingsDir(t, tc.records, "the branch leaks a handle"),
			FindingsOpts{Kind: "accepted", Undecided: true})
		if tc.want == "" {
			if strings.Contains(out, "leaks a handle") {
				t.Errorf("%s: the covered branch chain is dropped:\n%s", name, out)
			}
			continue
		}
		if !strings.Contains(out, tc.want+"\n") || !strings.Contains(out, "# 1 branch review finding(s)") {
			t.Errorf("%s: want %q and the header line naming it:\n%s", name, tc.want, out)
		}
	}
}

// TestACaughtBranchFindingFollowsTheReadLifecycle checks that a branch finding caught
// after an install is taken as read by a mark and returns as new when its class
// retires.
func TestACaughtBranchFindingFollowsTheReadLifecycle(t *testing.T) {
	dir := branchFindingsDir(t, []Record{installedAt("fix", "handle", 4000)}, "the branch leaks a handle")
	findingsOut(t, dir, FindingsOpts{Kind: "accepted", Undecided: true})
	markRead(t, dir)
	_, readPart := sections(t, findingsOut(t, dir, FindingsOpts{Kind: "accepted", Undecided: true}))
	if !strings.Contains(readPart, "leaks a handle") {
		t.Fatalf("a mark takes the caught finding as read:\n%s", readPart)
	}
	if err := Retire(io.Discard, dir, "fix", "wrong tell", "removed"); err != nil {
		t.Fatal(err)
	}
	newPart, _ := sections(t, findingsOut(t, dir, FindingsOpts{Kind: "accepted", Undecided: true}))
	if !strings.Contains(newPart, "leaks a handle") {
		t.Errorf("retiring its class returns the branch finding as new:\n%s", newPart)
	}
}

// TestEachChainCorpusCountsItsOwnChains checks that match, register, reject and score
// count a branch-findings class over the branch reviews alone and a review-findings
// class over the commit chains alone, when one finding text recurs in both.
func TestEachChainCorpusCountsItsOwnChains(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Chdir(t.TempDir())
	corpusDir := func() string {
		dir := findingsDir(t, nil, []map[string]any{c("the commit leaks a handle")},
			[]map[string]any{c("an unrelated nit")}, []map[string]any{c("another nit")})
		branch := filepath.Join(dir, branchreview.Component)
		writeStream(t, filepath.Join(branch, "reviews.h1.jsonl"),
			branchRow(5000, "b1", branchreview.PhaseFindings), branchRow(5200, "b2", branchreview.PhaseClean))
		writeStream(t, filepath.Join(branch, "rulings.h1.jsonl"),
			receipt(5100, "b1", ruling(1, "ACCEPTED", "", "", "the branch leaks a handle")))
		return dir
	}
	const cutoff = 9000
	scope := ScopeFlags{ScopeAll: true}
	for corpus, tc := range map[string]struct{ unit, baseline string }{
		CorpusReviewFindings: {UnitChain, "1/3"},
		CorpusBranchFindings: {UnitBranch, "1/2"},
	} {
		dir := corpusDir()
		var buf strings.Builder
		if err := Match(&buf, dir, MatchOpts{Regex: "leaks a handle", Kind: "accepted", Corpus: corpus,
			ScopeFlags: scope, InstalledTS: cutoff}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), "# registration baseline: "+tc.baseline+" chains") {
			t.Errorf("%s: match counts %s; got:\n%s", corpus, tc.baseline, buf.String())
		}

		frozen := registeredBaseline(t, dir, RegisterOpts{Match: "leaks a handle", Kind: "defect",
			Corpus: corpus, ScopeFlags: scope, InstalledTS: cutoff})
		check(t, corpus+": register freezes", frozen, tc.baseline)
		recorded, _ := Load(dir)
		check(t, corpus+": the record's unit", UnitOf(recorded[0]), tc.unit)
		entries := asList(recorded[0][EvidenceKey])
		if len(entries) != 1 {
			t.Fatalf("%s: one frozen evidence entry, got %v", corpus, entries)
		}
		check(t, corpus+": the evidence entry names the unit", entries[0].(map[string]any)["unit"], tc.unit)

		buf.Reset()
		if err := Score(&buf, dir, ScoreOpts{ID: str(recorded[0]["id"]), JSON: true}); err != nil {
			t.Fatal(err)
		}
		var scored []struct {
			Before      map[string]any `json:"before"`
			Observation struct {
				Counts struct {
					Unit string `json:"unit"`
				} `json:"counts"`
			} `json:"observation"`
		}
		if err := json.Unmarshal([]byte(buf.String()), &scored); err != nil || len(scored) != 1 {
			t.Fatalf("%s: score JSON %q: %v", corpus, buf.String(), err)
		}
		before := scored[0].Before
		check(t, corpus+": score counts the before-window", fmt.Sprintf("%v/%v", before["hits"], before["chains"]), tc.baseline)
		check(t, corpus+": the observation names the record's unit", scored[0].Observation.Counts.Unit, tc.unit)

		rejectDir := corpusDir()
		if err := Reject(discard{}, rejectDir, RejectOpts{Prose: testProse, Class: "handle leak",
			Match: "leaks a handle", Kind: "defect", Corpus: corpus, Reason: "no fix",
			ScopeFlags: scope, RejectedTS: cutoff}); err != nil {
			t.Fatalf("%s: reject: %v", corpus, err)
		}
		rejected, _ := Load(rejectDir)
		b := rejected[0]["baseline"].(map[string]any)
		check(t, corpus+": reject freezes", fmt.Sprintf("%d/%d", numInt(b["hits"]), numInt(b["units"])), tc.baseline)
	}
}

// TestScoreReadsEachChainStoreForItsOwnRecordsAlone checks that an unreadable chain
// store fails scoring a record counted over it and leaves a record counted over the
// other store scorable: the branch store for a branch-findings record, the commit
// ledger for a review-findings record.
func TestScoreReadsEachChainStoreForItsOwnRecordsAlone(t *testing.T) {
	for _, tc := range []struct{ unreadable, fails, scores string }{
		{filepath.Join(branchreview.Component, "reviews.h1.jsonl"), "branch-fix", "commit-fix"},
		{"adjudication.h2.jsonl", "commit-fix", "branch-fix"},
	} {
		branch := branchClass(installedAt("branch-fix", "handle", 4000))
		dir := findingsDir(t, []Record{installedAt("commit-fix", "handle", 4000), branch},
			[]map[string]any{c("the commit leaks a handle")})
		if err := os.MkdirAll(filepath.Join(dir, tc.unreadable), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := Score(io.Discard, dir, ScoreOpts{ID: tc.scores, JSON: true}); err != nil {
			t.Errorf("unreadable %s: %s reads no such store: %v", tc.unreadable, tc.scores, err)
		}
		if err := Score(io.Discard, dir, ScoreOpts{ID: tc.fails, JSON: true}); err == nil {
			t.Errorf("unreadable %s: %s must fail over a store it cannot read", tc.unreadable, tc.fails)
		}
	}
}

// TestChainCoverageReadsTheClassCorpus checks ChainCoverage per class corpus and
// chain channel: a branch-findings class decides branch findings alone, as an
// ordinary covering class at any time, and a review-findings class keeps its
// caught-after split on a branch chain.
func TestChainCoverageReadsTheClassCorpus(t *testing.T) {
	f := Finding{Verdict: "ACCEPTED", Text: "the branch leaks a handle"}
	commit := Chain{Channel: ChannelCommit, StartTS: 5000}
	branch := Chain{Channel: ChannelBranch, StartTS: 5000}
	rejected := branchClass(reviewRecord("fix", "handle", "defect", "rejected"))
	for name, tc := range map[string]struct {
		class           Record
		ch              Chain
		covering, after []string
	}{
		"a branch class covers a branch chain after its split":  {branchClass(installedAt("fix", "handle", 4000)), branch, []string{"fix"}, nil},
		"a branch class covers no commit chain":                 {branchClass(installedAt("fix", "handle", 4000)), commit, nil, nil},
		"a rejected branch class covers a branch chain":         {rejected, branch, []string{"fix"}, nil},
		"a rejected branch class covers no commit chain":        {rejected, commit, nil, nil},
		"a review class covers a commit chain":                  {installedAt("fix", "handle", 4000), commit, []string{"fix"}, nil},
		"a review class catches a branch chain after its split": {installedAt("fix", "handle", 4000), branch, nil, []string{"fix"}},
	} {
		covering, after := ChainCoverage(tc.ch, f, DecidingClasses([]Record{tc.class}))
		if !reflect.DeepEqual(covering, tc.covering) || !reflect.DeepEqual(after, tc.after) {
			t.Errorf("%s: want covering %v caught %v, got %v %v", name, tc.covering, tc.after, covering, after)
		}
	}
}

// TestMatchShowsThePriorDecisionsThatCoverItsCorpus checks that match lists a prior
// decision exactly when its class covers the matched corpus's chains: a branch-findings
// match meets a review-findings class, and a review-findings match meets no
// branch-findings class. A listed decision names its corpus.
func TestMatchShowsThePriorDecisionsThatCoverItsCorpus(t *testing.T) {
	for corpus, tc := range map[string]struct {
		prior Record
		shown bool
	}{
		CorpusBranchFindings: {reviewRecord("prior", "handle", "defect", "rejected"), true},
		CorpusReviewFindings: {branchClass(reviewRecord("prior", "handle", "defect", "rejected")), false},
	} {
		dir := findingsDir(t, []Record{tc.prior}, []map[string]any{c("the commit leaks a handle")})
		branch := filepath.Join(dir, branchreview.Component)
		writeStream(t, filepath.Join(branch, "reviews.h1.jsonl"), branchRow(5000, "b1", branchreview.PhaseFindings))
		writeStream(t, filepath.Join(branch, "rulings.h1.jsonl"),
			receipt(5100, "b1", ruling(1, "ACCEPTED", "", "", "the branch leaks a handle")))
		var buf strings.Builder
		if err := Match(&buf, dir, MatchOpts{Regex: "leaks a handle", Kind: "accepted", Corpus: corpus}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(buf.String(), "prior decision(s) cover"); got != tc.shown {
			t.Errorf("%s: prior decision shown %v, want %v:\n%s", corpus, got, tc.shown, buf.String())
		}
		if label := "corpus=" + CorpusOf(tc.prior); tc.shown && !strings.Contains(buf.String(), label) {
			t.Errorf("%s: prior decision lacks %s:\n%s", corpus, label, buf.String())
		}
	}
}

// TestOverlapSharesABranchReviewThroughOneFinding checks Overlap per chain channel:
// a branch chain is shared only when one finding matches both regexes, and a commit
// chain is shared when each regex matches any of its findings.
func TestOverlapSharesABranchReviewThroughOneFinding(t *testing.T) {
	leak := Finding{Verdict: "ACCEPTED", Text: "the branch leaks a handle"}
	drop := Finding{Verdict: "ACCEPTED", Text: "the branch drops an error"}
	for name, tc := range map[string]struct {
		channel, prior string
		shared         int
	}{
		"a branch review with two different findings":    {ChannelBranch, "drops an error", 0},
		"a branch review with one finding matching both": {ChannelBranch, "branch leaks", 1},
		"a commit chain with two different findings":     {ChannelCommit, "drops an error", 1},
	} {
		chains := []Chain{{Channel: tc.channel, Findings: []Finding{leak, drop}}}
		shared, total, err := Overlap(reviewRecord("prior", tc.prior, "defect", "rejected"), chains,
			mustCompile(t, "leaks a handle"), "accepted")
		if err != nil {
			t.Fatal(err)
		}
		check(t, name+": shared/total", []int{shared, total}, []int{tc.shared, 1})
	}
}

// TestRegisterRefusesABranchClassOverARejectionOfItsFindings checks that a
// branch-findings candidate is refused over a standing branch-findings rejection whose
// regex matches the same branch findings, and registers beside one that matches a
// different finding of the same branch review, or beside a review-findings rejection.
// It supersedes a branch-findings rejection and refuses to supersede a review-findings
// one, which would reopen that rejection on commit chains.
func TestRegisterRefusesABranchClassOverARejectionOfItsFindings(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Chdir(t.TempDir())
	for name, tc := range map[string]struct {
		prior      Record
		supersedes string
		want       string
	}{
		"a branch rejection of another finding":  {branchClass(reviewRecord("prior", "drops an error", "defect", "rejected")), "", ""},
		"a branch rejection of the same finding": {branchClass(reviewRecord("prior", "leaks a handle", "defect", "rejected")), "", "rejected on"},
		"a review rejection of the same finding": {reviewRecord("prior", "leaks a handle", "defect", "rejected"), "", ""},
		"superseding a branch rejection":         {branchClass(reviewRecord("prior", "leaks a handle", "defect", "rejected")), "prior", ""},
		"superseding a review rejection":         {reviewRecord("prior", "leaks a handle", "defect", "rejected"), "prior", "supersedes only its own corpus"},
	} {
		dir := findingsDir(t, []Record{tc.prior}, []map[string]any{c("a commit defect no class names")})
		branch := filepath.Join(dir, branchreview.Component)
		writeStream(t, filepath.Join(branch, "reviews.h1.jsonl"), branchRow(5000, "b1", branchreview.PhaseFindings))
		writeStream(t, filepath.Join(branch, "rulings.h1.jsonl"), receipt(5100, "b1",
			ruling(1, "ACCEPTED", "", "", "the branch leaks a handle"),
			ruling(2, "ACCEPTED", "", "", "the branch drops an error")))
		err := Register(discard{}, dir, RegisterOpts{Prose: testProse, Class: "handle leak", Match: "leaks a handle",
			Kind: "defect", Corpus: CorpusBranchFindings, ScopeFlags: ScopeFlags{ScopeAll: true}, InstalledTS: 9000,
			Tier: "guard", HookID: "test-guard", Target: "steer-hooks.py", Supersedes: tc.supersedes})
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: want error %q, got %v", name, tc.want, err)
		}
	}
}
