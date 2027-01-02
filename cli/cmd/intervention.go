package cmd

import (
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/steer-sh/steer-cli/internal/cadence"
	"github.com/steer-sh/steer-cli/internal/checkscope"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/evidence"
	"github.com/steer-sh/steer-cli/internal/gate/mine"
	"github.com/steer-sh/steer-cli/internal/guardscope"
	"github.com/steer-sh/steer-cli/internal/sessions"
	"github.com/steer-sh/steer-cli/internal/status"
	"github.com/steer-sh/steer-cli/internal/tier"
)

// snapshotFreshnessNote says how old the transcript snapshot these counts read is.
// score never rebuilds it: `steer report refresh` is the one writer of the snapshot
// store, so this names that command rather than re-reading the harnesses here. A
// reader who does not know the snapshot's age cannot tell a quiet window from an
// unread one.
func snapshotFreshnessNote(last, now time.Time) string {
	const how = "; `steer report refresh` re-reads the harnesses' transcripts"
	if last.IsZero() {
		return "# these counts read the stored transcript snapshot, whose last refresh " +
			"this machine does not record" + how
	}
	return fmt.Sprintf("# these counts read the transcript snapshot refreshed %s, %d days ago%s",
		last.Format(time.RFC3339), int(now.Sub(last).Hours()/24), how)
}

// scopeFlags holds the eligibility-scope flags a `steer fix` subcommand takes.
type scopeFlags struct{ mine.ScopeFlags }

// scopeAllUsage is --scope-all's help where the flag sets a record's scope.
const scopeAllUsage = "eligibility scope: every unit (exclusive with the scope predicates)"

// bind registers the five --scope-* flags on fs, with allUsage as --scope-all's help.
func (f *scopeFlags) bind(fs *pflag.FlagSet, allUsage string) {
	fs.BoolVar(&f.ScopeAll, "scope-all", false, allUsage)
	fs.StringSliceVar(&f.ScopeHarness, "scope-harness", nil, scopeHarnessUsage)
	fs.StringVar(&f.ScopeRepo, "scope-repo", "", "eligibility scope: regex on the repository root basename")
	fs.StringVar(&f.ScopeRepoRoot, "scope-repo-root", "", scopeRepoRootUsage)
	fs.StringVar(&f.ScopePath, "scope-path", "", "eligibility scope: regex on a repo-relative changed path")
}

// interventionFlags holds the flag values of the `steer fix` subcommands.
type interventionFlags struct {
	ledger string

	findingsKind         string
	searchKind           string
	findingsSince        float64
	findingsStrictJoins  bool
	findingsIncludeEmpty bool
	findingsUndecided    bool
	findingsJSON         bool

	matchKind        string
	matchStrictJoins bool
	matchCorpus      string
	matchSignalKind  string
	matchShowResidue bool
	matchScope       scopeFlags
	matchInstalledTS int64

	registerClass         string
	registerMatch         string
	registerKind          string
	registerCorpus        string
	registerSignalKind    string
	registerTier          string
	registerTarget        string
	registerRuleID        string
	registerRuleScope     string
	registerAddendumID    string
	registerAddendumScope string
	registerNotMech       string
	registerHookID        string
	registerHookScope     string
	registerCheckID       string
	registerNote          string
	registerProblem       string
	registerIntervent     string
	registerSupersedes    string
	registerInstalledTS   int64
	registerForce         bool
	registerScope         scopeFlags

	rejectClass      string
	rejectMatch      string
	rejectKind       string
	rejectCorpus     string
	rejectSignalKind string
	rejectReason     string
	rejectReopen     string
	rejectReopenMtch string
	rejectReopenAt   int
	rejectNote       string
	rejectProblem    string
	rejectIntervent  string
	rejectRejectedTS int64
	rejectForce      bool
	rejectScope      scopeFlags

	scopeScope scopeFlags
	scopeSetTS int64
	scopeForce bool

	scoreID   string
	scoreAll  bool
	scoreJSON bool

	listJSON bool

	describeProblem   string
	describeIntervent string
	retireReason      string
	retireStatus      string

	backfillApply bool
}

const findingsKindUsage = "accepted|repaired|deferred|rejected|both; " +
	"repaired and deferred split accepted by the ACCEPTED, not fixed ruling"

const scopeHarnessUsage = "eligibility scope: harness ids the class is measured on (repeatable or comma-separated)"

const scopeRepoRootUsage = "eligibility scope: the exact repository root the class is measured in, " +
	"which two checkouts sharing a basename do not share"

// The prose flags are required because a class name is a label, not an explanation.
// A reader arriving at a record months later has neither the evidence nor the session
// that produced it, so the record carries both halves in its own words.
const problemUsage = "one sentence naming what goes wrong, readable without the session that found it (required)"

const interventionUsage = "one sentence naming what this fix does about it (required)"

const rejectInterventionUsage = "one sentence naming the fix considered, or that none was found (required)"

const corpusUsage = "evidence corpus the class is counted over: review-findings (by chain), " +
	"branch-findings (by branch review) or transcript-friction (by session)"

const signalKindUsage = "transcript-friction only: the classifier kind the class is counted over " +
	"(any|user_corrections|user_rejections|tool_failures|hook_blocks)"

// bindCheckTier freezes the check a check-tier record names, from the repository the
// command runs in. Every other rung binds nothing here and gets a nil map.
func bindCheckTier(tierValue, checkID string, scopeHarness []string) (map[string]any, error) {
	if !tier.IsCheck(tierValue) {
		return nil, nil
	}
	root, err := repoRootOf(".")
	if err != nil {
		return nil, err
	}
	ids, err := guardscope.Normalize(scopeHarness)
	if err != nil {
		return nil, err
	}
	return checkscope.Bind(tierValue, root, checkID, ids)
}

// storedSessions reads the transcript-session snapshot store. A machine that never
// refreshed it has none, and a session-corpus write then refuses for want of a
// baseline rather than freezing an empty one.
func storedSessions() []mine.SessionUnit {
	units, _ := sessions.Load(sessions.StateDir())
	return units
}

// liveFirings reads this machine's guard audit streams less the rows an exclusion
// retires.
func liveFirings() []mine.Firing {
	firings, _ := mine.LoadStoreFirings(evidence.AuditStores()...)
	return evidence.WithoutExcluded(firings, evidence.Exclusions())
}

// newInterventionCommands builds the fix tree's subcommands and the flag storage they
// share.
func newInterventionCommands() (*interventionFlags, []*cobra.Command) {
	v := &interventionFlags{}
	out := func() io.Writer { return os.Stdout }

	match := &cobra.Command{
		Use:   "match REGEX",
		Short: "Test a candidate class regex against the corpus",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mine.Match(out(), gateConfig().StateDir, mine.MatchOpts{
				Ledger:      v.ledger,
				Regex:       args[0],
				Kind:        v.matchKind,
				StrictJoins: v.matchStrictJoins,
				Corpus:      v.matchCorpus,
				SignalKind:  v.matchSignalKind,
				ShowResidue: v.matchShowResidue,
				Sessions:    storedSessions(),

				ScopeFlags:  v.matchScope.ScopeFlags,
				InstalledTS: v.matchInstalledTS,
			})
		},
	}
	m := match.Flags()
	m.StringVar(&v.matchKind, "kind", "accepted",
		"accepted|repaired|deferred|rejected|both; repaired and deferred split accepted by the ACCEPTED, not fixed ruling")
	m.BoolVar(&v.matchStrictJoins, "strict-joins", false, "round-joined rows only")
	m.StringVar(&v.matchCorpus, "corpus", mine.CorpusReviewFindings, corpusUsage)
	m.StringVar(&v.matchSignalKind, "signal-kind", "", signalKindUsage)
	m.BoolVar(&v.matchShowResidue, "show-residue", false,
		"list the frequent terms among the findings this regex misses")
	v.matchScope.bind(m, "count the registration baseline over every unit (exclusive with the scope predicates)")
	m.Int64Var(&v.matchInstalledTS, "installed-ts", 0,
		"baseline cutoff, as register takes it (default now); needs a scope")

	register := &cobra.Command{
		Use:   "register",
		Short: "Record a fix with the baseline it is measured against",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := guardscope.Check(v.registerTier, v.registerScope.ScopeAll,
				v.registerScope.ScopeHarness, v.registerForce); err != nil {
				return err
			}
			checkFacts, err := bindCheckTier(v.registerTier, v.registerCheckID, v.registerScope.ScopeHarness)
			if err != nil {
				return err
			}
			if err := prepareState(); err != nil {
				return err
			}
			return mine.Register(out(), gateConfig().StateDir, mine.RegisterOpts{
				Ledger:     v.ledger,
				Class:      v.registerClass,
				Match:      v.registerMatch,
				Kind:       v.registerKind,
				Corpus:     v.registerCorpus,
				SignalKind: v.registerSignalKind,
				Sessions:   storedSessions(),
				Firings:    liveFirings(),
				Tier:       v.registerTier,
				Target:     v.registerTarget,
				Note:       v.registerNote,
				Prose: mine.Prose{
					Problem:      v.registerProblem,
					Intervention: v.registerIntervent,
				},
				HookID:          v.registerHookID,
				HookScope:       v.registerHookScope,
				CheckID:         v.registerCheckID,
				CheckFacts:      checkFacts,
				RuleID:          v.registerRuleID,
				RuleScope:       v.registerRuleScope,
				AddendumID:      v.registerAddendumID,
				AddendumScope:   v.registerAddendumScope,
				NotMechanizable: v.registerNotMech,
				Supersedes:      v.registerSupersedes,
				InstalledTS:     v.registerInstalledTS,
				Force:           v.registerForce,
				ScopeFlags:      v.registerScope.ScopeFlags,
			})
		},
	}
	r := register.Flags()
	r.StringVar(&v.registerClass, "class", "", "class name (required)")
	r.StringVar(&v.registerMatch, "match", "", "regex defining class membership (required)")
	r.StringVar(&v.registerKind, "kind", "defect", "defect|false-positive")
	r.StringVar(&v.registerCorpus, "corpus", mine.CorpusReviewFindings, corpusUsage)
	r.StringVar(&v.registerSignalKind, "signal-kind", "", signalKindUsage)
	r.StringVar(&v.registerTier, "tier", "", "type of fix: check|guard|instruction|reviewed|review (required)")
	r.StringVar(&v.registerTarget, "target", "", "file the fix landed in (required)")
	r.StringVar(&v.registerHookID, "hook-id", "",
		"steer-manifest key, matching the audit log's hook_name; required for a guard tier")
	r.StringVar(&v.registerHookScope, "hook-scope", "",
		"guard store owning --hook-id: project|global (default: whichever holds it, refusing both)")
	r.StringVar(&v.registerCheckID, "check-id", "",
		"id in .steer/checks/manifest.json naming the declared check; required for a check tier")
	r.StringVar(&v.registerRuleID, "rule-id", "",
		"steer-manifest rules key naming the installed prose; required for an instruction or reviewed tier")
	r.StringVar(&v.registerRuleScope, "rule-scope", "",
		"store owning --rule-id: project|global (default: whichever holds it, refusing both)")
	r.StringVar(&v.registerAddendumID, "addendum-id", "",
		"steer-manifest review_addendum key naming the installed entry; required for a review tier")
	r.StringVar(&v.registerAddendumScope, "addendum-scope", "",
		"store owning --addendum-id: project|global (default: whichever holds it, refusing both)")
	r.StringVar(&v.registerNotMech, mine.NotMechanizableFlag, "",
		"why a repository check and a pre-tool guard cannot detect this class; "+
			"required for an instruction or reviewed tier")
	r.StringVar(&v.registerNote, "note", "", "free-text note")
	r.StringVar(&v.registerProblem, "problem", "", problemUsage)
	r.StringVar(&v.registerIntervent, "intervention", "", interventionUsage)
	r.StringVar(&v.registerSupersedes, "supersedes", "", "id of a record this replaces")
	r.Int64Var(&v.registerInstalledTS, "installed-ts", 0, "install timestamp (default now)")
	r.BoolVar(&v.registerForce, "force", false, "record despite a zero baseline, a blocking rejection or the guard's earlier blocks")
	v.registerScope.bind(r, scopeAllUsage)
	for _, name := range []string{"class", "match", "tier", "target", "problem", "intervention"} {
		_ = register.MarkFlagRequired(name)
	}

	reject := &cobra.Command{
		Use:   "reject",
		Short: "Record a class examined and refused",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := prepareState(); err != nil {
				return err
			}
			return mine.Reject(out(), gateConfig().StateDir, mine.RejectOpts{
				Ledger:      v.ledger,
				Class:       v.rejectClass,
				Match:       v.rejectMatch,
				Kind:        v.rejectKind,
				Corpus:      v.rejectCorpus,
				SignalKind:  v.rejectSignalKind,
				Sessions:    storedSessions(),
				Reason:      v.rejectReason,
				Reopen:      v.rejectReopen,
				ReopenMatch: v.rejectReopenMtch,
				ReopenAt:    v.rejectReopenAt,
				Note:        v.rejectNote,
				Prose: mine.Prose{
					Problem:      v.rejectProblem,
					Intervention: v.rejectIntervent,
				},
				RejectedTS: v.rejectRejectedTS,
				Force:      v.rejectForce,
				ScopeFlags: v.rejectScope.ScopeFlags,
			})
		},
	}
	rj := reject.Flags()
	rj.StringVar(&v.rejectClass, "class", "", "class name (required)")
	rj.StringVar(&v.rejectMatch, "match", "", "regex defining class membership (required)")
	rj.StringVar(&v.rejectKind, "kind", "defect", "defect|false-positive")
	rj.StringVar(&v.rejectCorpus, "corpus", mine.CorpusReviewFindings, corpusUsage)
	rj.StringVar(&v.rejectSignalKind, "signal-kind", "", signalKindUsage)
	rj.StringVar(&v.rejectReason, "reason", "", "why no gate was installed (required)")
	rj.StringVar(&v.rejectReopen, "reopen", "", "the observation that would make this worth reconsidering (required)")
	rj.StringVar(&v.rejectReopenMtch, "reopen-match", "", "regex for the subset the reopen threshold counts; required when --reopen-at is set")
	rj.IntVar(&v.rejectReopenAt, "reopen-at", 0, "chain count at which --reopen-match reopens this refusal")
	rj.StringVar(&v.rejectNote, "note", "", "free-text note")
	rj.StringVar(&v.rejectProblem, "problem", "", problemUsage)
	rj.StringVar(&v.rejectIntervent, "intervention", "", rejectInterventionUsage)
	rj.Int64Var(&v.rejectRejectedTS, "rejected-ts", 0, "rejection timestamp (default now)")
	rj.BoolVar(&v.rejectForce, "force", false, "record despite a zero baseline")
	v.rejectScope.bind(rj, scopeAllUsage)
	for _, name := range []string{"class", "match", "reason", "reopen", "problem", "intervention"} {
		_ = reject.MarkFlagRequired(name)
	}

	scope := &cobra.Command{
		Use:   "scope ID",
		Short: "Install a frozen scope on a legacy, unscoped record",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// A legacy record names its tier already, so the scope it is about to
			// be given answers to the same rule a fresh registration does.
			tier, err := recordTier(args[0])
			if err != nil {
				return err
			}
			if err := guardscope.Check(tier, v.scopeScope.ScopeAll, v.scopeScope.ScopeHarness, v.scopeForce); err != nil {
				return err
			}
			if err := prepareState(); err != nil {
				return err
			}
			return mine.ScopeSet(out(), gateConfig().StateDir, args[0], mine.ScopeSetOpts{
				Ledger:     v.ledger,
				Sessions:   storedSessions(),
				ScopeFlags: v.scopeScope.ScopeFlags,
				ScopeSetTS: v.scopeSetTS,
				Force:      v.scopeForce,
			})
		},
	}
	sc := scope.Flags()
	v.scopeScope.bind(sc, scopeAllUsage)
	sc.Int64Var(&v.scopeSetTS, "scope-set-ts", 0, "migration timestamp opening the after-window (default now)")
	sc.BoolVar(&v.scopeForce, "force", false, "record despite a zero scoped baseline")

	score := &cobra.Command{
		Use:   "score",
		Short: "Recompute before/after incidence and the observation",
		RunE: func(cmd *cobra.Command, args []string) error {
			ev := evidence.Gather(evidence.Options{
				GateStateDir: gateConfig().StateDir,
				Ledger:       v.ledger,
			})
			if !v.scoreJSON {
				fmt.Fprintln(out(), snapshotFreshnessNote(
					cadence.LastRefresh(cadence.StateDir()), time.Now()))
			}
			return mine.Score(out(), gateConfig().StateDir, mine.ScoreOpts{
				Ledger:       v.ledger,
				ID:           v.scoreID,
				All:          v.scoreAll,
				JSON:         v.scoreJSON,
				Sessions:     ev.Sessions,
				Firings:      ev.Firings,
				AuditPresent: ev.AuditPresent,
				CheckRuns:    ev.CheckRuns,
				CheckRepos:   ev.CheckRepos,

				FixtureReceipts:    ev.FixtureReceipts,
				FixtureHost:        ev.FixtureHost,
				FixtureProjectRoot: ev.FixtureProjectRoot,
			})
		},
	}
	s := score.Flags()
	s.StringVar(&v.scoreID, "id", "", "score only this record")
	s.BoolVar(&v.scoreAll, "all", false, "include reworked and removed records")
	s.BoolVar(&v.scoreJSON, "json", false, "emit JSON")

	list := &cobra.Command{
		Use:   "list",
		Short: "Show every recorded fix and refusal",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mine.List(out(), gateConfig().StateDir, v.listJSON)
		},
	}
	list.Flags().BoolVar(&v.listJSON, "json", false, "emit JSON")

	describe := &cobra.Command{
		Use:   "describe ID",
		Short: "Rewrite a record's explanation, and nothing else",
		Long: "Rewrite a record's explanation, and nothing else.\n\n" +
			"Wording is not evidence, so this writes the two prose fields and leaves the\n" +
			"id, the match, the scope, the baseline, the instrument and both windows\n" +
			"exactly as they were. Correcting a description never restarts a measurement.\n" +
			"An omitted flag keeps the value the record already carries.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := prepareState(); err != nil {
				return err
			}
			return mine.Describe(out(), gateConfig().StateDir, args[0], mine.DescribeOpts{
				Problem:      v.describeProblem,
				Intervention: v.describeIntervent,
			})
		},
	}
	describe.Flags().StringVar(&v.describeProblem, "problem", "", problemUsage)
	describe.Flags().StringVar(&v.describeIntervent, "intervention", "", interventionUsage)

	retire := &cobra.Command{
		Use:   "retire ID",
		Short: "Stop tracking a fix — mark it reworked or removed",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := prepareState(); err != nil {
				return err
			}
			stateDir := gateConfig().StateDir
			if err := mine.Retire(out(), stateDir, args[0], v.retireReason, v.retireStatus); err != nil {
				return err
			}
			printRetiredFix(cmd.ErrOrStderr(), stateDir, args[0])
			return nil
		},
	}
	retire.Flags().StringVar(&v.retireReason, "reason", "", "why (required)")
	retire.Flags().StringVar(&v.retireStatus, "status", "removed", "reworked|removed")
	_ = retire.MarkFlagRequired("reason")

	backfill := &cobra.Command{
		Use:   "backfill-evidence",
		Short: "List the baseline units an older record counted, where they still exist",
		Long: "List the baseline units an older record counted, where they still exist.\n\n" +
			"A record registered before evidence lists existed names no session or chain\n" +
			"that justified it. This recomputes each such record's before-window hits from\n" +
			"the ledger and session snapshots on this machine and marks every entry\n" +
			"recomputed. Units whose transcripts or rows are gone stay missing, and a unit\n" +
			"ingested or adjudicated after registration can match, so each line shows the\n" +
			"units that match now beside the hits the baseline froze. A later run adds only\n" +
			"the units a backfilled record lacks. It writes only with --apply.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := prepareState(); err != nil {
				return err
			}
			return mine.BackfillEvidence(out(), gateConfig().StateDir, mine.BackfillEvidenceOpts{
				Ledger:   v.ledger,
				Sessions: storedSessions(),
				Apply:    v.backfillApply,
			})
		},
	}
	backfill.Flags().BoolVar(&v.backfillApply, "apply", false, "write the lists")

	cmds := []*cobra.Command{match, register, reject, scope, score, list, describe, retire, backfill}

	findings := &cobra.Command{
		Use:   "findings",
		Short: "Emit adjudicated findings grouped by chain",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mine.Findings(out(), gateConfig().StateDir, mine.FindingsOpts{
				Ledger:       v.ledger,
				Kind:         v.findingsKind,
				Since:        v.findingsSince,
				StrictJoins:  v.findingsStrictJoins,
				IncludeEmpty: v.findingsIncludeEmpty,
				Undecided:    v.findingsUndecided,
				JSON:         v.findingsJSON,
			})
		},
	}
	f := findings.Flags()
	f.StringVar(&v.findingsKind, "kind", "accepted", findingsKindUsage)
	f.Float64Var(&v.findingsSince, "since", 0, "only the last N days")
	f.BoolVar(&v.findingsStrictJoins, "strict-joins", false, "round-joined commit rows and ruled branch reviews only")
	f.BoolVar(&v.findingsIncludeEmpty, "include-empty", false, "keep chains with no findings")
	f.BoolVar(&v.findingsUndecided, "undecided", false,
		"drop the chains a live class already covers, and mark the covered findings in the rest")
	f.BoolVar(&v.findingsJSON, "json", false, "emit JSON")

	search := &cobra.Command{
		Use:   "search WORDS...",
		Short: "List the undecided findings that share the most words with a description",
		Long: "List the undecided findings that share the most words with a description.\n\n" +
			"Each argument is one search, so quote it. A rare word counts for more than a\n" +
			"common one. It matches words, not meaning, so name the kind of mistake and add\n" +
			"synonyms. It searches the findings an earlier /steer-report pass read, and every\n" +
			"undecided finding when no pass recorded a read. It records nothing as read.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mine.Search(out(), gateConfig().StateDir, mine.SearchOpts{
				Ledger:  v.ledger,
				Kind:    v.searchKind,
				Queries: args,
			})
		},
	}
	search.Flags().StringVar(&v.searchKind, "kind", "accepted", findingsKindUsage)
	cmds = append([]*cobra.Command{findings, search}, cmds...)
	return v, cmds
}

var interventionCmd = &cobra.Command{
	Use:     "fix",
	Aliases: []string{"intervention"},
	Short:   "Register, refuse and score the fixes a recurring problem motivates",
	Long: `fix is the writer and scorer of the measured-fix loop: it tests a candidate
problem regex against a body of evidence, freezes an eligibility rule and a baseline at
registration, and reports the effect range that baseline earns afterwards.

A record names the evidence it is counted over and the item that evidence counts by.
This engine reads the review history by review sequence; a record from other evidence is
carried unscored rather than scored against evidence it was never authored over.

findings dumps the adjudicated review findings that a candidate class is read from, and
search finds the past ones that share the most words with a description.
steer intervention is the same command set under its former name.`,
}

func init() {
	v, cmds := newInterventionCommands()
	interventionCmd.AddCommand(cmds...)
	interventionCmd.PersistentFlags().StringVar(&v.ledger, "ledger", "",
		"Override the adjudication ledger path (a single file, not the shard glob)")
	rootCmd.AddCommand(interventionCmd)
}

// recordTier reads one intervention's tier, so a scope written onto an existing
// record is held to the rule its tier implies. An unreadable inventory yields an
// empty tier, which is not a guard tier and adds no refusal of its own.
func recordTier(id string) (string, error) {
	records, err := mine.Load(gateConfig().StateDir)
	if err != nil {
		return "", nil
	}
	for _, record := range records {
		if fmt.Sprint(record["id"]) == id {
			return fmt.Sprint(record["tier"]), nil
		}
	}
	return "", nil
}

// printRetiredFix tells the reader that a retire left the fix it tracked installed,
// and names the command that removes it. It prints nothing once the fix is gone.
func printRetiredFix(w io.Writer, stateDir, id string) {
	records, _ := mine.Load(stateDir)
	root := repoRootOrNone()
	for _, r := range records {
		if fmt.Sprint(r["id"]) != id {
			continue
		}
		a := cadence.ArtifactOf(r, cadence.ArtifactSources{RepoRoot: root, Addendum: gateAddendum(root)})
		if a == nil || (a.State != cadence.ArtifactPresent && a.State != cadence.ArtifactChanged) {
			return
		}
		t := fmt.Sprint(r["tier"])
		unnamed := *a
		unnamed.ID = ""
		switch {
		case a.Changed() && tier.IsCheck(t):
			// The id now names another check, which this record never tracked.
			fmt.Fprintf(w, "Retired %s: check %s is %s; that is another check, so this names nothing to remove.\n",
				id, a.ID, a.Detail)
		case !boundHere(a, root):
			// The remove command acts on the checkout it runs in, so name the one holding the fix.
			fmt.Fprintf(w, "Retired %s: %s; it stays installed in %s, so run its remove command there.\n",
				id, status.RemovalPhrase(t, &unnamed), a.Repo)
		case removedFromWorkingTree(t, a):
			// The gate reads a project entry at HEAD, so the removal waits on a commit.
			fmt.Fprintf(w, "Retired %s: %s; its removal is not committed yet, so commit %s for the commit gate to stop reading it.\n",
				id, status.RemovalPhrase(t, &unnamed), projectManifestPath())
		default:
			fmt.Fprintf(w, "Retired %s: %s.\n", id, status.RemovalPhrase(t, a))
		}
		return
	}
}

// removedFromWorkingTree reports a project review entry or reviewed rule that HEAD
// still holds and the working tree's store no longer does; a reviewed rule that lost
// its review section counts as removed. A store that cannot be read reports false.
func removedFromWorkingTree(t string, a *cadence.Artifact) bool {
	if a.Scope != claude.ProjectScope {
		return false
	}
	switch kind, _ := tier.Of(t); kind {
	case tier.Review:
		entries, err := claude.ListAddendum(claude.ProjectScope)
		if err != nil {
			return false
		}
		return !slices.ContainsFunc(entries, func(e claude.ManagedAddendumEntry) bool { return e.ID == a.ID })
	case tier.Reviewed:
		// ArtifactOf already compared the working tree with HEAD.
		return a.Detail == cadence.RemovedAtHead || a.Detail == cadence.UnreviewedAtHead
	}
	return false
}
