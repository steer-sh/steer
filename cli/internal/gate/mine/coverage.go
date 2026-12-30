package mine

import (
	"regexp"
	"sort"
)

// Deciding is one live class decision, compiled, that may cover a review finding.
// Corpus is the chain corpus the record is counted over, which decides the channels
// it covers (coversChannel). Kind is the record's normalized verdict filter: the verdict a
// finding must carry for this class to speak about it. Active marks an installed
// fix, SplitTS is where its after-window opens (SplitTS, or scope_set_ts for a legacy
// record scoped later, as Score opens it), and Scope is its stored scope:
// nil for a legacy record, which Score reads over the whole corpus. BadScope marks a
// stored scope that does not parse, which Score refuses.
type Deciding struct {
	ID       string
	Corpus   string
	Kind     string
	Pattern  *regexp.Regexp
	Active   bool
	SplitTS  float64
	Scope    *Scope
	BadScope bool
}

// DecidingClasses compiles the records that may cover a review finding: a live
// status, a chain corpus (decidingCorpus), and a normalized kind of accepted or
// rejected. A record whose regex does not compile is skipped.
func DecidingClasses(records []Record) []Deciding {
	var out []Deciding
	for _, r := range records {
		status := str(r["status"])
		if status != "active" && status != "rejected" {
			continue
		}
		corpus := decidingCorpus(r)
		if corpus == "" {
			continue
		}
		kind := RecordKindFilter(r)
		if kind != "accepted" && kind != "rejected" {
			continue
		}
		pattern, err := compilePattern(str(r["match"]))
		if err != nil {
			continue
		}
		scope, _, err := ParseScope(r)
		after := SplitTS(r)
		if v := numFloat(r["scope_set_ts"]); v != 0 {
			after = v
		}
		out = append(out, Deciding{ID: str(r["id"]), Corpus: corpus, Kind: kind, Pattern: pattern,
			Active: status == "active", SplitTS: after, Scope: scope, BadScope: err != nil})
	}
	return out
}

// decidingCorpus is the chain corpus whose class may decide a review finding:
// review-findings counted by chain or branch-findings counted by branch, and empty
// for any other record.
func decidingCorpus(r Record) string {
	switch c, u := CorpusOf(r), UnitOf(r); {
	case c == CorpusReviewFindings && u == UnitChain, c == CorpusBranchFindings && u == UnitBranch:
		return c
	}
	return ""
}

// coversChannel reports whether a class of corpus decides a finding on a chain of
// channel. A branch-findings class decides branch review findings alone; a
// review-findings class decides both channels.
func coversChannel(corpus, channel string) bool {
	return corpus != CorpusBranchFindings || channel == ChannelBranch
}

// overlapRecords are the records Match lists as prior decisions for a candidate of
// corpus: those of every corpus whose classes cover that corpus's channel
// (coversChannel). A branch-findings candidate meets review-findings classes too; a
// review-findings candidate meets no branch-findings class.
func overlapRecords(records []Record, corpus string) []Record {
	if corpus != CorpusBranchFindings {
		return recordsForCorpus(records, corpus)
	}
	var out []Record
	for _, r := range records {
		if c := CorpusOf(r); c == CorpusBranchFindings || c == CorpusReviewFindings {
			out = append(out, r)
		}
	}
	return out
}

// FindingsOfKind are the chain's findings carrying the requested verdict.
func FindingsOfKind(ch Chain, kind string) []Finding {
	return ChainHits(ch, matchEveryFinding, kind)
}

var matchEveryFinding = regexp.MustCompile("")

// CoveringIDs are the ids of the classes that cover one finding, sorted so the
// same finding reads the same way on every run. A class covers a finding when the
// finding carries the verdict the class was authored against and the class regex
// matches its text. A class authored against accepted findings therefore cannot
// cover a rejected one, whatever kind the reader asked to see.
func CoveringIDs(f Finding, deciding []Deciding) []string {
	covering, _ := ChainCoverage(Chain{}, f, deciding)
	return covering
}

// ChainCoverage splits the classes matching one finding of ch, each list sorted.
// covering decides the finding as CoveringIDs does, within coversChannel.
// caughtAfter holds the active review-findings classes a branch chain matched at or
// after their split, on a chain their scope holds: that finding stays shown as
// evidence about those fixes, whatever other class covers it. Every other class that
// matches, including an active branch-findings class, covers it.
func ChainCoverage(ch Chain, f Finding, deciding []Deciding) (covering, caughtAfter []string) {
	for _, d := range deciding {
		if !coversChannel(d.Corpus, ch.Channel) || !KindFilter(f, d.Kind) || !d.Pattern.MatchString(f.Text) {
			continue
		}
		if ch.Channel == ChannelBranch && d.Corpus == CorpusReviewFindings && d.Active && numFloat(ch.StartTS) >= d.SplitTS &&
			!d.BadScope && (d.Scope == nil || d.Scope.Classify(ch) == Eligible) {
			caughtAfter = append(caughtAfter, d.ID)
			continue
		}
		covering = append(covering, d.ID)
	}
	sort.Strings(covering)
	sort.Strings(caughtAfter)
	return covering, caughtAfter
}

// HasUncovered reports whether any finding of ch is covered by no class, as
// ChainCoverage reads it: a branch finding an active review-findings class caught after its split
// is uncovered, whatever other class covers it. One covered finding does not decide
// the others: a residual unclassified finding is the evidence a reader still has to
// cluster.
func HasUncovered(ch Chain, findings []Finding, deciding []Deciding) bool {
	for _, f := range findings {
		if covering, caught := ChainCoverage(ch, f, deciding); len(covering) == 0 || len(caught) > 0 {
			return true
		}
	}
	return false
}
