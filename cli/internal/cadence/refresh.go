// Package cadence is the deterministic tier of the steer feedback loop: it runs
// on a schedule, spends no model tokens, and writes a queue of work for the
// /steer-report skill to finish. It reads both miners — the commit-review ledger
// (via internal/gate/mine) and the transcript digest (via internal/report) — and
// emits the one candidate-record contract. The miners stay separate code; this
// orchestrator is the one place allowed to read both.
package cadence

import (
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/steer-sh/steer-cli/internal/gate"
	"github.com/steer-sh/steer-cli/internal/gate/mine"
	"github.com/steer-sh/steer-cli/internal/report"
	"github.com/steer-sh/steer-cli/internal/sessions"
)

// QueueVersion is the schema version of the queue file the skill reads. v6 adds
// checks: the open steps in the repository's check tier. v7 adds observation.checks
// to each intervention. v8 adds observation.checks.registered_host and other_host,
// and leaves a fix registered on another host out of the coverage queue. v9 adds
// artifact to each intervention, and queues a record whose fix is absent or unreadable.
// v10 adds artifact.removed, and queues a record whose fix the archive records as
// removed after its split. v11 removes the auto-denials corpus row. v12 replaces
// the per-cluster transcript candidates with one pointer row. v13 queues no record
// for a ledger its resolver owes or closed as a miss. v14 queues no record for an
// unknown scope or a session with no project. v15 carries scope.repo_root, the
// exact repository root a v3 scope binds. v16 reads the transcript candidate from
// this host's session snapshots and adds refreshed_at and fix to the transcript
// corpus row. v17 adds observation.review: what the commit reviewer did with a
// reviewed rule. v18 adds observation.review.matched: the group each matched chain
// falls in. v19 counts branch review chains in the review pointer's
// undecided_chains and the review corpus row, never in interventions. v20 adds the
// retired-binding check kind.
const QueueVersion = 20

// DefaultWindowDays is the transcript look-back a refresh and a status read use
// when no --days is given.
const DefaultWindowDays = 30

// maxCandidateExamples bounds the snippets a pointer row carries. The row exists
// to say how big the ungrouped pile is; the examples show its shape, and the
// whole pile is the digest's to serve.
const maxCandidateExamples = 5

// Corpus and unit tags of the contract. The display packages branch on these, so
// a reader's sentence is chosen by the corpus that produced a row, never by which
// of the row's fields happen to be set.
const (
	CorpusReviewFindings = "review-findings"
	CorpusTranscript     = "transcript-friction"
)

// Incidence is a before/after chain count in the scored contract.
type Incidence struct {
	Hits  int     `json:"hits"`
	Units int     `json:"units"`
	Rate  float64 `json:"rate"`
}

// Intervention is a full contract record the deterministic tier already scored and
// flagged as needing attention. It carries a match, produced by register.
type Intervention struct {
	ID    string `json:"id"`
	Class string `json:"class"`
	// Problem and Intervention are the record's own explanation: what goes wrong,
	// and what this record does about it. The queue is read by a skill that was
	// not in the session that authored the class, so the explanation travels with
	// the work rather than being re-derived from the regex.
	Problem      string           `json:"problem"`
	Intervention string           `json:"intervention"`
	Match        string           `json:"match"`
	Corpus       string           `json:"corpus"`
	Unit         string           `json:"unit"`
	Tier         string           `json:"tier"`
	Target       string           `json:"target"`
	HookID       string           `json:"hook_id,omitempty"`
	Before       Incidence        `json:"before"`
	After        Incidence        `json:"after"`
	Observation  mine.Observation `json:"observation"`
	// Artifact is the fix the record binds and where it stands now, null on a
	// declined record.
	Artifact *Artifact `json:"artifact"`
	// Scope is the frozen eligibility rule, null on a legacy record.
	Scope *Scope `json:"scope"`
	// BeforeCoverage and AfterCoverage account for each window under that scope.
	BeforeCoverage Coverage `json:"before_coverage"`
	AfterCoverage  Coverage `json:"after_coverage"`
	// SignalKind is the classifier kind a session-unit class is counted over, empty
	// on a chain-unit record.
	SignalKind string `json:"signal_kind,omitempty"`
}

// Candidate points at a pile of evidence no problem covers yet — one row per
// corpus, never one row per item in the pile. Neither corpus can name a problem
// on its own: a review finding has no class regex until the skill authors one,
// and a transcript cluster is keyed on the user's own wording, so it groups
// verbatim repeats and nothing else. A row therefore carries no match and no
// title of its own; grouping the pile is the skill's job.
type Candidate struct {
	Corpus string `json:"corpus"`
	// Examples are the strongest few items of the pile, for a reader who wants its
	// shape without leaving the terminal. They are evidence, never a problem name.
	Examples []string `json:"examples,omitempty"`
	// Review-findings pointer: the chains carrying a finding no class has decided,
	// and the command that prints them.
	UndecidedChains int    `json:"undecided_chains,omitempty"`
	Dump            string `json:"dump,omitempty"`
	// Transcript-friction pointer: the correction clusters no problem covers. A
	// count here counts phrasings, so it is never a recurrence of one problem.
	UngroupedClusters int `json:"ungrouped_clusters,omitempty"`
	// Unread is set only by a reader that applied the read marks; the queue file
	// leaves it unset.
	Unread *bool `json:"unread,omitempty"`
}

// CorpusStatus reports one corpus's presence and size on this machine. A corpus
// absent here (an adopter with no ledger) still emits a row, never an error.
type CorpusStatus struct {
	Corpus  string `json:"corpus"`
	Present bool   `json:"present"`
	Size    int    `json:"size"`
	// RefreshedAt is when the snapshot build behind the transcript candidate ran,
	// on the transcript row when that build covers the queried window and scope.
	// The queue file leaves it out: it changes with every build, and the queue's
	// bytes are the nudge's change key (QueueHash). Status carries it.
	RefreshedAt string `json:"-"`
	// Fix is the command that builds the snapshots the transcript candidate needs,
	// on the transcript row when no complete build covers the queried window and
	// scope. The queue then carries no transcript candidate, which is no reading of
	// zero corrections.
	Fix string `json:"fix,omitempty"`
}

// Queue is the deterministic tier's output: the work the skill finishes. Its
// content is deterministic — two refreshes over the same evidence produce byte-
// identical queues, so the timestamp lives in a sibling file, not here.
type Queue struct {
	Version       int            `json:"version"`
	Interventions []Intervention `json:"interventions"`
	Unscored      []string       `json:"unscored"`
	Candidates    []Candidate    `json:"candidates"`
	Corpora       []CorpusStatus `json:"corpora"`
	// Checks are the open steps in the repository the refresh ran in, empty when
	// the caller named none.
	Checks []CheckWork `json:"checks"`
}

// Options are the inputs to a refresh. State dirs are passed in so a test can
// point them at fixtures; the command fills them from the gate config.
type Options struct {
	GateStateDir string // commit-review state: interventions.jsonl + ledger shards
	Ledger       string // single-ledger override, or "" for the shard glob
	WindowDays   int    // transcript look-back
	// ScanScope selects which sessions the transcript scan reads. The zero
	// value reads every project.
	ScanScope report.Scope
	// SessionsDir and Host locate the snapshot shard the transcript candidate
	// reads; "" resolves to sessions.StateDir() and gate.HostID().
	SessionsDir string
	Host        string
	// RepoRoot is the Git root whose check tier the queue reports, "" outside a
	// repository. The caller resolves it; Refresh runs no git command.
	RepoRoot string
	// Addendum is the review addendum the commit gate reads in RepoRoot, loaded by
	// the caller; nil leaves every review-tier artifact unread.
	Addendum *gate.Addendum
	// Evidence is every corpus a scoring pass reads, gathered by the caller. A caller
	// that leaves it zero scores the ledger alone; the session engine then reports
	// missing evidence rather than a range it cannot support.
	Evidence mine.EvidenceSet
}

// Refresh runs the deterministic tier and returns the queue. It never calls a
// model. Errors from one corpus do not abort the others: a machine missing a
// ledger still gets its transcript half.
func Refresh(opts Options) (*Queue, error) {
	q := &Queue{
		Version:       QueueVersion,
		Interventions: []Intervention{},
		Unscored:      []string{},
		Candidates:    []Candidate{},
		Corpora:       []CorpusStatus{},
		Checks:        checkWork(opts.RepoRoot),
	}

	// --- score every record an engine reads ----------------------------------
	records, _ := mine.Load(opts.GateStateDir)
	ev := opts.Evidence
	if ev.Chains == nil {
		rows, _ := mine.LoadRows(opts.GateStateDir, opts.Ledger)
		ev.Chains = mine.BuildChains(rows, false)
	}
	if ev.BranchChains == nil {
		ev.BranchChains, _ = mine.LoadBranchChains(opts.GateStateDir, opts.Ledger)
	}
	chains := ev.Chains

	for _, r := range records {
		status := str(r["status"])
		if status != "active" && status != "rejected" {
			continue // reworked/removed are history, not pending work
		}
		// A record from a corpus no engine reads is routed to unscored rather than
		// scored against evidence it was never authored over.
		if !mine.Scorable(r) {
			q.Unscored = append(q.Unscored, str(r["id"]))
			continue
		}
		scored, err := mine.ScoreWith(r, ev)
		if err != nil {
			continue
		}
		observation := observationOf(scored["observation"])
		artifact := ArtifactOf(r, ArtifactSources{RepoRoot: opts.RepoRoot, Addendum: opts.Addendum})
		if !needsAttention(observation, scored["scope"], str(scored["tier"]), artifact) {
			continue
		}
		prose := mine.ProseOf(r)
		q.Interventions = append(q.Interventions, Intervention{
			ID:           str(scored["id"]),
			Class:        str(scored["class"]),
			Problem:      prose.Problem,
			Intervention: prose.Intervention,
			Match:        str(r["match"]),
			Corpus:       mine.CorpusOf(r),
			Unit:         mine.UnitOf(r),
			Tier:         str(scored["tier"]),
			Target:       str(scored["target"]),
			HookID:       str(scored["hook_id"]),
			Before:       incidenceOf(scored["before"]),
			After:        incidenceOf(scored["after"]),
			Observation:  observation,
			Artifact:     artifact,

			Scope:          ScopeOf(scored["scope"]),
			BeforeCoverage: CoverageOf(scored["before_coverage"]),
			AfterCoverage:  CoverageOf(scored["after_coverage"]),
			SignalKind:     str(scored["signal_kind"]),
		})
	}
	sort.Slice(q.Interventions, func(i, j int) bool { return q.Interventions[i].ID < q.Interventions[j].ID })
	sort.Strings(q.Unscored)

	// --- review-findings candidate pointer: undecided chains + dump -----------
	// The dump reads branch review chains beside the commit chains.
	reviewChains := append(append([]mine.Chain{}, chains...), ev.BranchChains...)
	undecided := undecidedChains(reviewChains, records)
	if undecided > 0 {
		q.Candidates = append(q.Candidates, Candidate{
			Corpus:          CorpusReviewFindings,
			UndecidedChains: undecided,
			Dump:            "steer fix findings --undecided",
		})
	}

	// --- transcript-friction candidate pointer: this host's stored corrections --
	transcriptRow := CorpusStatus{Corpus: CorpusTranscript}
	clusters, refreshedAt, covered := storedCorrections(opts)
	if covered {
		transcriptRow.RefreshedAt = refreshedAt
		if len(clusters) > 0 {
			q.Candidates = append(q.Candidates, transcriptCandidate(clusters))
		}
	} else {
		transcriptRow.Fix = refreshFix(opts.WindowDays, opts.ScanScope)
	}
	sortCandidates(q.Candidates)

	// --- corpus sweep: one row per corpus, present when it holds data ---------
	transcriptRow.Size = len(ev.Sessions)
	transcriptRow.Present = transcriptRow.Size > 0
	q.Corpora = []CorpusStatus{
		{Corpus: CorpusReviewFindings, Present: len(reviewChains) > 0, Size: len(reviewChains)},
		transcriptRow,
	}

	return q, nil
}

// needsAttention is field-derived. A recurrence, an unreadable guard audit log, a
// coverage cause, an unfrozen scope, a fix that is absent or unreadable, a fix
// whose text drifted from the record's baseline, or a fix the archive
// records as removed after the split gives the reader something to
// inspect;
// quiet eligible work stays in the inventory without manufacturing a repair. A
// guard whose audit log is present and records no block is NOT attention: the
// zero is a reading, and the tier that writes no audit rows keeps Applicable
// false.
func needsAttention(obs mine.Observation, scope any, t string, artifact *Artifact) bool {
	if obs.Recurrence.Occurred || artifact.Missing() || artifact.NeedsBaseline(t) || artifact.RemovalRecorded() {
		return true
	}
	if mine.MissingCoverage(obs) {
		return true
	}
	return scope == nil
}

func observationOf(v any) mine.Observation {
	if obs, ok := v.(mine.Observation); ok {
		return obs
	}
	data, err := json.Marshal(v)
	if err != nil {
		return mine.Observation{}
	}
	var obs mine.Observation
	if json.Unmarshal(data, &obs) != nil {
		return mine.Observation{}
	}
	return obs
}

// undecidedChains counts chains carrying an accepted finding that no live class
// decision covers. The eligibility rules live in mine.DecidingClasses and the
// coverage in mine.ChainCoverage, which the findings dump shares, so the queue's
// count and the dump's view of the same corpus cannot drift apart. It is an upper
// bound the skill refines by clustering the dump.
func undecidedChains(chains []mine.Chain, records []mine.Record) int {
	deciding := mine.DecidingClasses(records)
	count := 0
	for _, ch := range chains {
		accepted := mine.FindingsOfKind(ch, "accepted")
		if len(accepted) == 0 {
			continue
		}
		if mine.HasUncovered(ch, accepted, deciding) {
			count++
		}
	}
	return count
}

func incidenceOf(v any) Incidence {
	m, _ := v.(map[string]any)
	if m == nil {
		return Incidence{}
	}
	return Incidence{Hits: numInt(m["hits"]), Units: numInt(m["chains"]), Rate: numFloat(m["rate"])}
}

func sortCandidates(cs []Candidate) {
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].Corpus < cs[j].Corpus })
}

// transcriptCandidate folds every correction cluster into the one row that says
// how many there are. It keeps the digest's order, which report.Finalize already
// ranks by occurrences weighted by session spread and breaks ties on the key, so
// the examples are the strongest few and a refresh over unchanged evidence stays
// byte-identical.
func transcriptCandidate(clusters []*report.Cluster) Candidate {
	c := Candidate{Corpus: CorpusTranscript, UngroupedClusters: len(clusters)}
	for _, cl := range clusters {
		if len(c.Examples) == maxCandidateExamples {
			break
		}
		c.Examples = append(c.Examples, cl.Pattern)
	}
	return c
}

// storedCorrections ranks the correction clusters in this host's snapshot shard
// over the queried window and scope, with when the covering build ran. It is false
// when no complete build of that shard covers them or the scope does not resolve.
func storedCorrections(opts Options) ([]*report.Cluster, string, bool) {
	dir, host := opts.SessionsDir, opts.Host
	if dir == "" {
		dir = sessions.StateDir()
	}
	if host == "" {
		host = gate.HostID()
	}
	now := time.Now()
	filter, err := opts.ScanScope.Filter(now.AddDate(0, 0, -opts.WindowDays))
	if err != nil {
		return nil, "", false
	}
	cov, ok := sessions.LoadCoverage(dir, host)
	if !ok || !cov.Covers(filter, opts.WindowDays, now) {
		return nil, "", false
	}
	units, err := sessions.LoadShardStrict(dir, host)
	if err != nil {
		return nil, "", false
	}
	return sessions.CorrectionClusters(units, filter), cov.ScannedAt.UTC().Format(time.RFC3339), true
}

// refreshFix is the snapshot build that covers a window and scope.
func refreshFix(windowDays int, scope report.Scope) string {
	fix := "steer report refresh"
	if windowDays != DefaultWindowDays {
		fix += " --days " + strconv.Itoa(windowDays)
	}
	switch scope {
	case report.ScopeRepo:
		fix += " --repo-only"
	case report.ScopeProject:
		fix += " --project-only"
	}
	return fix
}
