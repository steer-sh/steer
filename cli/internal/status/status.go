// Package status composes a read-only snapshot of the steer feedback loop, keyed
// on the failure class and what the corpus recorded about it rather than the hook.
// Collect reads the intervention inventory and review chains (mine), the
// attention subset (the pure cadence.Refresh), and the arming posture (claude).
// It never writes state. Terminal and TUI render this one struct; --json renders
// its projection (json.go).
package status

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"time"

	"github.com/steer-sh/steer-cli/internal/adjudication"
	"github.com/steer-sh/steer-cli/internal/builtinguard/policy"
	"github.com/steer-sh/steer-cli/internal/cadence"
	"github.com/steer-sh/steer-cli/internal/checks"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/codex"
	"github.com/steer-sh/steer-cli/internal/copilot"
	"github.com/steer-sh/steer-cli/internal/evidence"
	"github.com/steer-sh/steer-cli/internal/gate"
	"github.com/steer-sh/steer-cli/internal/gate/mine"
	"github.com/steer-sh/steer-cli/internal/gate/resolve"
	"github.com/steer-sh/steer-cli/internal/gate/reviewers"
	"github.com/steer-sh/steer-cli/internal/guard"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/mods"
	"github.com/steer-sh/steer-cli/internal/pi"
	"github.com/steer-sh/steer-cli/internal/report"
	"github.com/steer-sh/steer-cli/internal/sessions"
	"github.com/steer-sh/steer-cli/internal/steerbin"
)

// StatusVersion is the schema version of the emitted snapshot. It mirrors
// report.DigestVersion: --json is a stable agent contract, so bump this whenever
// the shape or semantics of SystemStatus change.
//
// EVERY COUNT IN THIS SNAPSHOT IS OBSERVATIONAL. The two windows are uncontrolled:
// an agent's standing instruction set can affect its behaviour, and no chain and
// no session records it. So the snapshot reports what the corpus
// recorded — hits, eligible units, window bounds, coverage, guard firings and the
// identities that counted each window — and the intervention's contribution to any
// change in those counts is unresolved. v11 removes the claim fields (verdict,
// p_value, effect, required_after, confounds, composition, instrument_drift,
// firings_applicable, attribution, chain_rate) and adds observation.
// v12 adds checks: the repository check tier, whose adoption, runner registration
// and observed execution are three separate readings. v13 adds observation.checks:
// a check-tier fix's executions in its window, counted on this machine. v14 adds
// posture.rules: each installed harness's rules section read against the manifest.
// v15 adds posture.masters[].trust: the harness's approval of the registered runner.
// v16 adds observation.checks.registered_host and other_host: a fix registered on
// another host is not missing coverage here. v17 adds interventions[].artifact: the
// fix a record binds and where it stands now. v18 adds rules and addenda: the
// instruction and review entries each store holds, a project addendum entry read
// both on disk and at HEAD. v19 adds posture.masters[].state `detached` and
// .store: an installed harness that runs none of a scope's guards. v20 adds
// interventions[].artifact.removed: a fix in place now that the archive records
// as removed after the record's split. v21 removes posture.denials,
// telemetry.denials_rows and the auto-denials corpus row. v22 adds coverage
// ledger_missed and ledger_overdue, and a ledger cause no longer files a record
// under repair. v23 extends that to an unknown scope and a session with no project.
// v25 adds observation.fixtures: what this machine knows about the stored cases
// behind a guard-tier fix. Its states answer attribution and freshness, never
// whether the guard blocks correctly in the field. v27 is the projection in json.go:
// one summary row per fix whose observation `steer fix score --json` carries,
// attention by id, hooks and presets from both scopes, resolver rows cut to their
// arming readings, scope.repo_root, and no chains. v28 adds posture.readiness: the
// answer `steer status` prints, so an agent reads trust and resolution with it.
// v29 adds posture.plugins: each harness's cached plugin copy, read against the
// stable executable. v33 adds hooks[].fixtures: every guard's stored cases, with or
// without a record. v34 adds the trust states approved, disabled, hooks-off and modified: Codex
// approval reads the saved hash and the enabled state.
// v35 adds posture.health: the verdict `steer status` prints, with its issues.
// v36 adds corpora[].refreshed_at and fix: the transcript candidate reads stored
// snapshots, and a row with fix has none.
// v37 adds the guard source state stamps-differ and guards[].stamps: a runner
// carrying a guard's current source under an old rule or identity.
// v39 removes team: Steer no longer reads a team lockfile.
// v40 adds rules[].review: a reviewed rule's paths on disk and at HEAD, and its state.
// v41 counts branch review chains in the review corpora[] row and the review
// candidate's undecided_chains; interventions[] still reads commit chains alone.
// v42 leaves the blocks of a guard Steer ships whose policy is unaudited out of
// telemetry.audit_firings and telemetry.harnesses[].firings.
const StatusVersion = 42

// recentChainLimit caps the chain list a snapshot carries.
const recentChainLimit = 20

// Options are the inputs to a collection. State dirs are passed in so a test can
// point them at fixtures; the command fills them from the gate config.
type Options struct {
	GateStateDir string // commit-review state: interventions.jsonl + ledger shards
	Ledger       string // single-ledger override, or "" for the shard glob
	Config       gate.Config
	WindowDays   int    // transcript look-back for the attention refresh
	Scope        string // active scope for the config-state read (default global)
	// InventoryScopes are the scopes whose hooks and presets the snapshot lists; empty
	// lists Scope alone. The TUI mutates the scope it lists, so it passes none.
	InventoryScopes []string
	// ScanScope selects which sessions the transcript scan reads. The zero
	// value reads every project.
	ScanScope report.Scope
	// RepoRoot is the Git root whose check tier the snapshot reports, "" outside
	// a repository. The caller resolves it; Collect runs no git command.
	RepoRoot string
	// Addendum is the review addendum the commit gate reads in RepoRoot, loaded by
	// the caller; nil leaves every review-tier artifact unread.
	Addendum *gate.Addendum
	// Evidence is every corpus a scoring pass reads. A caller leaving it zero gets
	// the ledger alone, and every session-unit record reports missing evidence.
	Evidence mine.EvidenceSet
	// ReviewerProbe is whether the configured reviewer CLI resolves, which the
	// readiness answer reads. The zero value checked nothing and raises no step.
	ReviewerProbe reviewers.Probe
}

// ScoredIntervention is one live intervention with its recomputed observation. It
// is the full inventory row, so an agent can see an already-decided class and skip
// re-proposing it. Before/After reuse cadence.Incidence, so one payload keys chain
// counts one way: units.
type ScoredIntervention struct {
	ID    string `json:"id"`
	Class string `json:"class"`
	// Problem and Intervention are the record's own explanation, authored when the
	// evidence was in hand: what goes wrong, and what this record does about it. A
	// class name is a label and cannot carry either, so every reader leads with
	// these. LegacyNote is the single free-text field that preceded them; it holds
	// implementation detail on the records that carry one and is never promoted.
	Problem      string            `json:"problem"`
	Intervention string            `json:"intervention"`
	LegacyNote   string            `json:"legacy_note,omitempty"`
	Match        string            `json:"match,omitempty"`
	Tier         string            `json:"tier"`
	Target       string            `json:"target"`
	Status       string            `json:"status"`
	HookID       string            `json:"hook_id,omitempty"`
	Before       cadence.Incidence `json:"before"`
	After        cadence.Incidence `json:"after"`
	Observation  mine.Observation  `json:"observation"`
	// Artifact is the fix the record binds and where it stands now, null on a
	// declined record.
	Artifact *cadence.Artifact `json:"artifact"`
	// Reason, Reopen and RejectedTS explain a refused class: why it was refused
	// and the condition that reopens it.
	Reason     string  `json:"reason,omitempty"`
	Reopen     string  `json:"reopen,omitempty"`
	RejectedTS float64 `json:"rejected_ts,omitempty"`
	// Scope is the frozen eligibility rule, null on a legacy record.
	Scope *cadence.Scope `json:"scope"`
	// BeforeCoverage and AfterCoverage account for each window under that scope.
	BeforeCoverage cadence.Coverage `json:"before_coverage"`
	AfterCoverage  cadence.Coverage `json:"after_coverage"`
	// Corpus and Unit name the evidence the class is counted over and what one
	// denominator entry is, so a reader never compares a chain rate to a session rate.
	Corpus string `json:"corpus"`
	Unit   string `json:"unit"`
	// SignalKind is the classifier kind a session-unit class is counted over.
	SignalKind string `json:"signal_kind,omitempty"`
}

// HookInfo is one registered managed hook in a scope.
type HookInfo struct {
	Name   string `json:"name"`
	Scope  string `json:"scope"`
	Source string `json:"source"`
	Rule   string `json:"rule,omitempty"`
	// Fixtures is the guard's stored cases read against the guard installed now,
	// in the shape a guard-tier record's score row carries, whether or not a record
	// names the guard. It is absent only when the guard left the store mid-read.
	Fixtures *mine.FixtureReceipt `json:"fixtures,omitempty"`
}

// CorpusRow is one corpus's presence, size and path on this machine. It carries
// the path cadence.CorpusStatus omits, so a reader knows where to look.
type CorpusRow struct {
	Corpus  string `json:"corpus"`
	Present bool   `json:"present"`
	Size    int    `json:"size"`
	Path    string `json:"path,omitempty"`
	// RefreshedAt and Fix are cadence.CorpusStatus's: on the transcript row, when
	// the snapshot build behind its candidate ran, or the command that builds one.
	RefreshedAt string `json:"refreshed_at,omitempty"`
	Fix         string `json:"fix,omitempty"`
}

// ChainSummary is one commit attempt's review outcome, without the finding text.
type ChainSummary struct {
	Host     string  `json:"host"`
	StartTS  float64 `json:"start_ts"`
	Rounds   int     `json:"rounds"`
	Files    int     `json:"files"`
	Findings int     `json:"findings"`
	Accepted int     `json:"accepted"`
	Rejected int     `json:"rejected"`
	Sessions int     `json:"sessions"`
	Terminal string  `json:"terminal,omitempty"`
}

// VerdictSummary counts live interventions by the field-derived action section.
type VerdictSummary struct {
	Total  int            `json:"total"`
	Counts map[string]int `json:"counts"`
}

// Trust states a harness reports for a registered hook. Approved means the saved hash
// equals the computed one, which is one prerequisite of a hook running and no proof
// that it ran. Modified means the two hashes differ, and names no cause: the handler
// changed or the harness hashes it another way. RecordPresent is a saved hash this
// comparison cannot cover.
const (
	TrustNotApplicable = "not-applicable"
	TrustUnknown       = "unknown"
	TrustApproved      = "approved"
	TrustDisabled      = "disabled"
	TrustHooksOff      = "hooks-off"
	TrustModified      = "modified"
	TrustRecordPresent = "record-present-unverified"
	TrustMissing       = "missing"
)

// Resolution states for the command a registration names. A harness runs the tool
// anyway when the command does not resolve, and reports nothing, so a registered
// channel that cannot run reads as armed everywhere else.
const (
	ResolveResolvable    = steerbin.Resolvable
	ResolveMissing       = steerbin.Missing
	ResolveUnknown       = steerbin.Unknown
	ResolveNotRegistered = "not-registered"
)

// ScopeArming is one harness and scope's registration state for a hook. Three
// separate readings, because registration alone proves the least of them:
// Registered is what the configuration says, Resolvable is whether the command
// resolves from THIS process, and Observed is when the channel last wrote to its
// own corpus.
type ScopeArming struct {
	Harness    string `json:"harness"`
	Scope      string `json:"scope"`
	Registered bool   `json:"registered"`
	Effective  bool   `json:"effective"`
	Timeout    int    `json:"timeout,omitempty"`
	// Trust is the harness's posture on this registration. Registration alone does
	// not prove enforcement on a harness that reviews hook trust.
	Trust string `json:"trust"`
	// Command is the command the registration names, verbatim.
	Command string `json:"command,omitempty"`
	// Resolvable is a PROXY and never a proof of enforcement: the hook runs under
	// the harness's environment, whose PATH may differ from this process's. It can
	// prove a command absent; it can never prove one runs.
	Resolvable string `json:"resolvable"`
	// Observed is the epoch second of the newest row this channel wrote, 0 when it
	// never wrote one. Never observed is not proof of breakage — nobody may have
	// attempted the action the channel fires on.
	Observed float64 `json:"observed,omitempty"`
	// ObservedCorpus names the corpus Observed was read from, "" when the channel
	// writes no corpus of its own and nothing can be observed. A corpus records no
	// scope, so both scopes of one harness report the same evidence.
	ObservedCorpus string `json:"observed_corpus,omitempty"`
}

// Master runtime states. The stamp names the runtime spliced into a registered
// master; the comparison is against the running binary's own runtime digest.
const (
	MasterCurrent       = "current"
	MasterStale         = "stale"
	MasterUnknown       = "unknown"
	MasterNotRegistered = "not-registered"
	// MasterDetached is an installed harness that runs none of a scope's guards:
	// the store holds guards and a master, and the harness registers no master or
	// one other than the store's.
	MasterDetached = "detached"
)

// MasterRuntime is one harness and scope's registered master and the runtime it
// carries. It reads the REGISTERED file, never the one the store resolves to: a
// migrated machine holds a master at both paths, and reporting the healthy new
// file while the stale registered one runs is the exact failure the stamp exists
// to end.
type MasterRuntime struct {
	Harness string `json:"harness"`
	Scope   string `json:"scope"`
	Path    string `json:"path,omitempty"`
	// Runtime is the master's runtime digest, "" when the file carries no stamp.
	Runtime string `json:"runtime,omitempty"`
	// Version is the CLI that wrote it, "" when unstamped.
	Version string `json:"version,omitempty"`
	// Expected is the running binary's runtime digest.
	Expected string `json:"expected"`
	State    string `json:"state"`
	// Store is the master the scope's store holds, set on a detached row: the file
	// the harness should run.
	Store string `json:"store,omitempty"`
	// Trust is what this machine can say about the harness's approval of the
	// registered runner, "" when none is registered.
	Trust string `json:"trust,omitempty"`
	// Observed is the epoch second of the newest row in the audit log beside this
	// registered master, 0 when the master never blocked a call.
	Observed float64 `json:"observed,omitempty"`
	// Sources reads the guard source the REGISTERED master embeds against the
	// scope's store files. Registration, runtime freshness, detachment and source
	// agreement are four facts, so this never folds into State.
	Sources *claude.SourceComparison `json:"sources,omitempty"`
	// StoreSources is the same reading for the master the store holds, set on a
	// detached row. A detached harness can register matching source, and a store
	// master that already covers the store is repaired by sync rather than by a
	// rebuild, so the two readings choose different repairs.
	StoreSources *claude.SourceComparison `json:"store_sources,omitempty"`
	// Installed reports the harness's configuration directory on this machine, which a
	// plain rebuild registers the scope's master in.
	Installed bool `json:"-"`
}

// SourcesDrifted reports that the registered master runs something other than
// the guard files in the store. A comparison that reached no answer never
// drifts, and a detached row never drifts here: StoreSourcesDrifted is the
// reading that bears on one.
func (m MasterRuntime) SourcesDrifted() bool {
	return !m.Detached() && m.Sources != nil &&
		m.Sources.Complete() && len(m.Sources.Drifted()) > 0
}

// StoreSourcesDrifted reports a detached row whose own store master does not
// carry the store's guards. It decides the ORDER of the repair: sync refuses a
// store its master does not cover, so that store needs a rebuild first.
func (m MasterRuntime) StoreSourcesDrifted() bool {
	return m.StoreSources != nil && m.StoreSources.Complete() &&
		len(m.StoreSources.Drifted()) > 0
}

// Stale reports whether this master needs a rebuild. An unstamped master is
// unknown rather than current: every store built before the stamp existed is
// unstamped, so treating absence as up to date would report exactly the machines
// that need the rebuild as healthy.
func (m MasterRuntime) Stale() bool { return m.State == MasterStale || m.State == MasterUnknown }

// Detached reports whether this harness runs none of the scope's guards.
func (m MasterRuntime) Detached() bool { return m.State == MasterDetached }

// Unarmed reports a row of an optional harness that registers no runner in its
// scope. Setup reads it, but its user may run that harness without Steer, so no
// notice, diagnostic or repair names it.
func (m MasterRuntime) Unarmed() bool {
	return m.Path == "" && harness.Optional(harness.ID(m.Harness))
}

// Rules section states. The manifest is what a record binds; the section is what
// the agent reads.
const (
	RulesCurrent = "current"
	RulesDrifted = "drifted"
	RulesUnknown = "unknown"
)

// RulesPresence is one installed harness and scope's rules section read against
// the manifest. A record keeps reading as live while its rule is absent from the
// document an agent loads, so this is the reading that says the rule reached it.
type RulesPresence struct {
	Harness string `json:"harness"`
	Scope   string `json:"scope"`
	Path    string `json:"path,omitempty"`
	// Expected counts the rules the manifest names in this scope.
	Expected int `json:"expected"`
	// Missing are the rule ids whose text the section does not carry.
	Missing []string `json:"missing"`
	// Extra are section lines the manifest does not name; the next sync removes them.
	Extra []string `json:"extra"`
	State string   `json:"state"`
}

// NeedsSync reports whether a rebuild would change this section, or whether the
// section could not be read at all.
func (r RulesPresence) NeedsSync() bool { return r.State != RulesCurrent }

// Builds names the two binaries a reader can be running against each other.
type Builds struct {
	Running BuildIdentity
	Hooks   BuildIdentity
}

// Posture is the arming and instrument state — what is guarding, and with what.
type Posture struct {
	Instrument string        `json:"instrument"`
	Reviewer   string        `json:"reviewer"`
	Ledger     string        `json:"ledger"`
	CommitGate []ScopeArming `json:"commit_gate"`
	// Resolver is the Stop-hook backfill arming per scope. Unresolved counts the
	// ledger rows still owing a transcript join — evidence the scorer withholds on.
	Resolver   []ScopeArming `json:"resolver"`
	Unresolved int           `json:"unresolved_rows"`
	// Masters is the runtime provenance of each registered guard master.
	Masters []MasterRuntime `json:"masters"`
	// Rules is each installed harness's rules section against the manifest.
	Rules []RulesPresence `json:"rules"`
	// Plugins is each harness's cached copy of the Steer plugin.
	Plugins []PluginCopy `json:"plugins"`
	// Mods is each enabled Claude Code mod read against its cached inspection.
	Mods []mods.Exposure `json:"mods"`
	// GuardInterpreter is whether this process finds the interpreter every guard
	// runner starts under.
	GuardInterpreter InterpreterReading `json:"guard_interpreter"`
	// Protection is whether Steer's self-protection guard stands where its setting
	// says it should.
	Protection ProtectionReading `json:"protection"`
	// BeforePR is whether the before-PR review gate stands where its setting says
	// it should.
	BeforePR ProtectionReading `json:"-"`
	// HookTimeout is the harness timeout, in seconds, a commit-gate registration
	// needs under the current reviewer timeout.
	HookTimeout int `json:"-"`
	// Builds is the running CLI's identity and the hooks' identity.
	Builds Builds `json:"-"`
}

// AttentionQueue is the subset of the loop needing action: the cadence queue
// minus its corpus sweep, which SystemStatus carries once at the top level.
type AttentionQueue struct {
	Interventions []cadence.Intervention `json:"interventions"`
	Unscored      []string               `json:"unscored"`
	Candidates    []cadence.Candidate    `json:"candidates"`
	// Checks are the open steps in the repository's check tier, the same rows the
	// queue carries.
	Checks []cadence.CheckWork `json:"checks"`
}

// HarnessTelemetry is one harness's share of the corpora, so a reader can tell a
// harness that contributed nothing from one that was never mined.
type HarnessTelemetry struct {
	Harness     string `json:"harness"`
	Sessions    int    `json:"sessions"`
	Firings     int    `json:"firings"`
	CheckBlocks int    `json:"check_blocks"`
	Chains      int    `json:"chains"`
}

// Telemetry reports corpus sizes — cheap line and row counts, no model call.
// CheckBlocks counts the check.sh Stop blocks recorded on this machine that no
// exclusion retires, the blocks a reading pass can take.
type Telemetry struct {
	ReviewChains     int                `json:"review_chains"`
	AuditFirings     int                `json:"audit_firings"`
	CheckBlocks      int                `json:"check_blocks"`
	SessionSnapshots int                `json:"session_snapshots"`
	Harnesses        []HarnessTelemetry `json:"harnesses"`
}

// SystemStatus is the one snapshot all render targets read. It is versioned so
// --json is a stable agent contract.
type SystemStatus struct {
	StatusVersion int                  `json:"status_version"`
	GeneratedAt   string               `json:"generated_at"`
	Posture       Posture              `json:"posture"`
	Checks        CheckTier            `json:"checks"`
	Interventions []ScoredIntervention `json:"interventions"`
	Summary       VerdictSummary       `json:"summary"`
	Chains        []ChainSummary       `json:"chains"`
	Attention     AttentionQueue       `json:"attention"`
	Telemetry     Telemetry            `json:"telemetry"`
	Corpora       []CorpusRow          `json:"corpora"`
	// Config state — what the dashboard panels mutate. Each reads fail-soft.
	Hooks   []HookInfo     `json:"hooks"`
	Rules   []RuleInfo     `json:"rules"`
	Addenda []AddendumInfo `json:"addenda"`
	// Stores a reader refused. Every config section above fails soft, so an
	// unreadable store would otherwise read as an empty inventory — the same
	// snapshot a machine with no guards produces, while the installed guards
	// still run.
	StoreProblems []StoreProblem `json:"store_problems"`
	// LegacyTeamLockfile is the path of a steer-team.lock.json left in the
	// repository, "" when there is none.
	LegacyTeamLockfile string `json:"-"`
	// PiCodemodeOnly names the Pi settings file whose codemode "only" mode leaves an
	// armed Pi commit gate no commit to accept; its Path is "" when there is none.
	PiCodemodeOnly PiCodemodeOnly `json:"-"`
	// ReviewerProbe is the caller's reading of the reviewer CLI, kept for the
	// readiness answer.
	ReviewerProbe reviewers.Probe `json:"-"`
}

// StoreProblem names a guard store whose manifest a reader refused, with the
// refusal. It states that the sections below it are incomplete, not empty.
type StoreProblem struct {
	Scope string `json:"scope"`
	Error string `json:"error"`
}

// Collect composes the snapshot. It never writes and every source fails soft: a
// missing ledger yields an empty section, never an error. GeneratedAt is the one
// non-deterministic field; a --json caller wanting byte stability clears it.
func Collect(opts Options) (*SystemStatus, error) {
	if opts.Scope == "" {
		opts.Scope = claude.GlobalScope
	}
	s := &SystemStatus{
		StatusVersion: StatusVersion,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Interventions: []ScoredIntervention{},
		Chains:        []ChainSummary{},
		Corpora:       []CorpusRow{},
		Summary:       VerdictSummary{Counts: map[string]int{}},
		Hooks:         []HookInfo{},
		ReviewerProbe: opts.ReviewerProbe,
	}

	// Full scored inventory + recent chains, read-only.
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

	s.Interventions = scoreInventory(records, ev,
		cadence.ArtifactSources{RepoRoot: opts.RepoRoot, Addendum: opts.Addendum})
	s.Summary = summarize(s.Interventions)
	s.Chains = recentChains(chains, recentChainLimit)

	// Attention subset, from the pure orchestrator function — no side effects.
	q, err := cadence.Refresh(cadence.Options{
		GateStateDir: opts.GateStateDir,
		Ledger:       opts.Ledger,
		WindowDays:   opts.WindowDays,
		ScanScope:    opts.ScanScope,
		RepoRoot:     opts.RepoRoot,

		Addendum: opts.Addendum,
		Evidence: ev,
	})
	if err == nil && q != nil {
		s.Attention = AttentionQueue{
			Interventions: q.Interventions,
			Unscored:      q.Unscored,
			Candidates:    markUnread(q.Candidates, cadence.LoadReadMarks(cadence.StateDir())),
			Checks:        q.Checks,
		}
		s.Corpora = corpusRows(q.Corpora, opts)
	} else {
		s.Attention = AttentionQueue{
			Interventions: []cadence.Intervention{},
			Unscored:      []string{},
			Candidates:    []cadence.Candidate{},
			Checks:        []cadence.CheckWork{},
		}
	}

	s.Posture = collectPosture(opts.Config, ev)
	s.Checks = collectChecks(opts.RepoRoot)
	s.Telemetry = telemetry(ev, checkBlocks())
	inventory := opts.InventoryScopes
	if len(inventory) == 0 {
		inventory = []string{opts.Scope}
	}
	for _, scope := range inventory {
		hooks, problems := collectHooks(scope)
		s.Hooks = append(s.Hooks, hooks...)
		s.StoreProblems = append(s.StoreProblems, problems...)
	}
	rules, problems := collectRules(opts.Addendum)
	s.Rules = rules
	s.StoreProblems = append(s.StoreProblems, problems...)
	s.StoreProblems = dedupeStoreProblems(s.StoreProblems)
	s.Addenda = AddendumInventory(opts.Addendum)
	s.LegacyTeamLockfile = legacyTeamLockfile(opts.RepoRoot)
	s.PiCodemodeOnly = piCodemodeOnly(s.Posture.CommitGate)
	return s, nil
}

// scoreInventory recomputes every live intervention's observation. Reworked and
// removed records are dropped as history, and a record from a corpus no engine
// reads is dropped too — Refresh reports it by id under Unscored. Both are the
// filters Refresh applies.
func scoreInventory(records []mine.Record, ev mine.EvidenceSet, src cadence.ArtifactSources) []ScoredIntervention {
	out := []ScoredIntervention{}
	for _, r := range records {
		st := str(r["status"])
		if st != "active" && st != "rejected" {
			continue
		}
		if !mine.Scorable(r) {
			continue
		}
		scored, err := mine.ScoreWith(r, ev)
		if err != nil {
			continue
		}
		scoredTier := str(scored["tier"])
		// The prose is read off the stored record, never off the scored copy: an
		// explanation is not a measurement output.
		prose := mine.ProseOf(r)
		out = append(out, ScoredIntervention{
			ID:           str(scored["id"]),
			Class:        str(scored["class"]),
			Problem:      prose.Problem,
			Intervention: prose.Intervention,
			LegacyNote:   prose.LegacyNote,
			Match:        str(r["match"]),
			Tier:         scoredTier,
			Target:       str(scored["target"]),
			Status:       str(scored["status"]),
			HookID:       str(scored["hook_id"]),
			Before:       incidenceOf(scored["before"]),
			After:        incidenceOf(scored["after"]),
			Observation:  observationOf(scored["observation"]),
			Artifact:     cadence.ArtifactOf(r, src),
			Reason:       str(scored["reason"]),
			Reopen:       str(scored["reopen"]),
			RejectedTS:   numFloat(r["rejected_ts"]),

			Scope:          cadence.ScopeOf(scored["scope"]),
			BeforeCoverage: cadence.CoverageOf(scored["before_coverage"]),
			AfterCoverage:  cadence.CoverageOf(scored["after_coverage"]),
			Corpus:         mine.CorpusOf(r),
			Unit:           mine.UnitOf(r),
			SignalKind:     str(scored["signal_kind"]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// summarize counts the inventory by the action section each observation files under.
func summarize(items []ScoredIntervention) VerdictSummary {
	counts := map[string]int{}
	for _, it := range items {
		counts[ActionFor(it.Observation, it.Scope, it.Tier, it.Artifact)]++
	}
	return VerdictSummary{Total: len(items), Counts: counts}
}

// recentChains returns the last limit chains by start time, newest last, with
// finding counts split by verdict.
func recentChains(chains []mine.Chain, limit int) []ChainSummary {
	start := 0
	if len(chains) > limit {
		start = len(chains) - limit
	}
	out := []ChainSummary{}
	for _, ch := range chains[start:] {
		accepted, rejected := 0, 0
		for _, f := range ch.Findings {
			switch f.Verdict {
			case "ACCEPTED":
				accepted++
			case "REJECTED":
				rejected++
			}
		}
		cs := ChainSummary{
			Host:     ch.Host,
			StartTS:  numFloat(ch.StartTS),
			Rounds:   ch.Rounds,
			Files:    ch.Files,
			Findings: len(ch.Findings),
			Accepted: accepted,
			Rejected: rejected,
			Sessions: len(ch.Sessions),
		}
		if ch.Terminal != nil {
			cs.Terminal = *ch.Terminal
		}
		out = append(out, cs)
	}
	return out
}

// collectPosture reads the arming state both scopes report for the commit gate
// and the resolver, plus the reviewer identity from the config.
func collectPosture(cfg gate.Config, ev mine.EvidenceSet) Posture {
	observed := observedChannels(ev)
	p := Posture{
		Instrument:       cfg.InstrumentID(),
		Reviewer:         cfg.ReviewerModel,
		Ledger:           cfg.LogFile(),
		CommitGate:       []ScopeArming{},
		Resolver:         []ScopeArming{},
		Masters:          []MasterRuntime{},
		Rules:            []RulesPresence{},
		Plugins:          PluginCopies(),
		Builds:           Builds{Running: RunningBuild(), Hooks: HooksBuild()},
		Mods:             ModExposures(),
		GuardInterpreter: ReadInterpreter(exec.LookPath),
		Protection:       ReadProtection(),
		BeforePR:         ReadBeforePR(),
		Unresolved:       resolve.CountUnresolved(cfg),
		HookTimeout:      cfg.HookTimeout(),
	}
	cwd, _ := gate.ProjectDir()
	claudeID := string(harness.ClaudeCode)
	codexID := string(harness.Codex)
	piID := string(harness.Pi)
	for _, scope := range []string{claude.ProjectScope, claude.GlobalScope} {
		g := claude.CommitGateHookArmed(scope)
		p.CommitGate = append(p.CommitGate, withEvidence(ScopeArming{
			Harness:    claudeID,
			Scope:      scope,
			Registered: g.Registered,
			Effective:  g.Effective(),
			Timeout:    g.Timeout,
			Trust:      TrustNotApplicable,
			Command:    g.Command,
		}, ledgerCorpus, observed.gateAt(harness.ClaudeCode, scope)))
		cg := codex.CommitGateArming(scope, cwd)
		p.CommitGate = append(p.CommitGate, withEvidence(ScopeArming{
			Harness:    codexID,
			Scope:      scope,
			Registered: cg.Registered,
			Effective:  cg.Effective(),
			Timeout:    cg.Timeout,
			Trust:      CodexTrust(cg),
			Command:    cg.Command,
		}, ledgerCorpus, observed.gate[codexID]))
		// Pi is optional: its rows appear where Pi is installed or its extension
		// registers either channel. One extension carries both, so both rows go
		// together.
		pg := pi.CommitGateArming(scope, cwd)
		pr := pi.ResolverArming(scope, cwd)
		piListed := !harness.Unlisted(harness.Pi) || pg.Registered || pr.Registered
		if piListed {
			p.CommitGate = append(p.CommitGate, withEvidence(ScopeArming{
				Harness:    piID,
				Scope:      scope,
				Registered: pg.Registered,
				Effective:  pg.Registered,
				Timeout:    pg.Timeout,
				Trust:      PiTrust(scope, cwd, pg.Path),
				Command:    pg.Command,
			}, ledgerCorpus, observed.gate[piID]))
		}
		// Copilot CLI's project gate is Claude Code's registration, so it has a
		// global row alone, where Copilot is installed or the file registers it.
		if scope == harness.GlobalScope {
			og := copilot.CommitGateArming(scope)
			if !harness.Unlisted(harness.Copilot) || og.Registered {
				p.CommitGate = append(p.CommitGate, withEvidence(ScopeArming{
					Harness:    string(harness.Copilot),
					Scope:      scope,
					Registered: og.Registered,
					Effective:  og.Effective(),
					Timeout:    og.Timeout,
					Trust:      TrustNotApplicable,
					Command:    og.Command,
				}, ledgerCorpus, observed.gateAt(harness.Copilot, scope)))
			}
		}
		// The resolver rides the turn-end events, with no matcher: registered is
		// effective. Claude Code's counts as registered on Stop and SubagentStop both,
		// as Codex's does. The rows follow the commit gate's harness order, because a
		// reader pairs a resolver row with the gate row it arms with.
		b := claude.BackfillHookArming(scope)
		p.Resolver = append(p.Resolver, withEvidence(ScopeArming{
			Harness:    claudeID,
			Scope:      scope,
			Registered: b.Complete,
			Effective:  b.Complete,
			Timeout:    b.Timeout,
			Trust:      TrustNotApplicable,
			Command:    b.Command,
		}, "", 0))
		cr := codex.ResolverArmingRow(scope, cwd)
		p.Resolver = append(p.Resolver, withEvidence(ScopeArming{
			Harness:    codexID,
			Scope:      scope,
			Registered: cr.Registered,
			Effective:  cr.Registered,
			Timeout:    cr.Timeout,
			Trust:      CodexTrust(cr),
			Command:    cr.Command,
		}, "", 0))
		if piListed {
			p.Resolver = append(p.Resolver, withEvidence(ScopeArming{
				Harness:    piID,
				Scope:      scope,
				Registered: pr.Registered,
				Effective:  pr.Registered,
				Timeout:    pr.Timeout,
				Trust:      PiTrust(scope, cwd, pr.Path),
				Command:    pr.Command,
			}, "", 0))
		}
		p.Masters = append(p.Masters, masterRuntimes(scope)...)
		p.Rules = append(p.Rules, RulesPresences(scope, guardRegistrars())...)
	}
	return p
}

// PiCodemodeOnly is a Pi settings file that hides the top-level bash tool, and the
// scopes whose Pi commit gate it leaves no commit to accept.
type PiCodemodeOnly struct {
	Path   string
	Scopes []string
}

// piCodemodeOnly reads Pi's codemode settings for a Pi started in this process's
// directory, and only where a Pi commit gate is registered in some scope.
func piCodemodeOnly(rows []ScopeArming) PiCodemodeOnly {
	var scopes []string
	for _, row := range rows {
		if harness.ID(row.Harness) == harness.Pi && row.Registered {
			scopes = append(scopes, row.Scope)
		}
	}
	if len(scopes) == 0 {
		return PiCodemodeOnly{}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return PiCodemodeOnly{}
	}
	if path := pi.CodemodeOnly(cwd); path != "" {
		return PiCodemodeOnly{Path: path, Scopes: scopes}
	}
	return PiCodemodeOnly{}
}

// InstalledRules reads every installed harness's rules section in the named
// scopes. It is the cheap read for a caller that needs no full Collect.
func InstalledRules(scopes ...string) []RulesPresence {
	out := []RulesPresence{}
	for _, scope := range scopes {
		out = append(out, RulesPresences(scope, guardRegistrars())...)
	}
	return out
}

// RulesPresences reads each installed target's rules section in one scope. A
// harness that is not installed gets no row: nothing reads its document, and a
// sync writes only to installed harnesses. An optional harness gets a row only
// where its document already carries a Steer rule. A read that fails yields an
// unknown row, never an error.
func RulesPresences(scope string, targets []harness.Registrar) []RulesPresence {
	out := []RulesPresence{}
	for _, target := range targets {
		if !target.Harness().Installed() || sharesClaudeProject(target.Harness().ID, scope) {
			continue
		}
		row := RulesPresence{
			Harness: string(target.Harness().ID),
			Scope:   scope,
			Missing: []string{},
			Extra:   []string{},
			State:   RulesUnknown,
		}
		presence, err := claude.TargetRulesPresence(scope, target)
		empty := err == nil && len(presence.Missing) == presence.Expected && len(presence.Extra) == 0
		if harness.Optional(target.Harness().ID) && (err != nil || empty) {
			continue
		}
		// An empty global section in a harness holding no Steer registration is one
		// never set up or one uninstall removed; either way a sync is not its repair.
		// A section it shares with a registered harness is read on that harness's row.
		if scope == harness.GlobalScope && !globallyRegistered(target.Harness().ID) &&
			(empty || sharedDocument(target, presence.Path, targets, globallyRegistered)) {
			continue
		}
		row.Path = presence.Path
		if err == nil {
			row.Expected = presence.Expected
			row.Missing, row.Extra = presence.Missing, presence.Extra
			row.State = RulesCurrent
			if presence.Drifted() {
				row.State = RulesDrifted
			}
		}
		out = append(out, row)
	}
	return out
}

// Corpus names a channel writes its evidence to. A channel with no name here
// writes no corpus of its own, so nothing about it can be observed.
const ledgerCorpus = "commit-review"

// channelEvidence is the newest row each channel wrote, by harness.
type channelEvidence struct {
	gate map[string]float64
}

// observedChannels reads the newest row each channel wrote. A row with no
// harness stamp counts for no harness rather than for all of them.
func observedChannels(ev mine.EvidenceSet) channelEvidence {
	out := channelEvidence{gate: map[string]float64{}}
	for _, ch := range ev.Chains {
		if !ch.HarnessKnown {
			continue
		}
		if ts := numFloat(ch.EndTS); ts > out.gate[ch.Harness] {
			out.gate[ch.Harness] = ts
		}
	}
	return out
}

// gateAt is the newest review a registration of id at scope could have written: a
// project registration also runs for each harness that borrows it
// (harness.ProjectRunners), whose reviews record under that harness.
func (c channelEvidence) gateAt(id harness.ID, scope string) float64 {
	var newest float64
	for _, runner := range scopeRunners(id, scope) {
		newest = max(newest, c.gate[string(runner)])
	}
	return newest
}

// scopeRunners names the harnesses whose work a registration of id at scope records.
func scopeRunners(id harness.ID, scope string) []harness.ID {
	if scope == harness.ProjectScope {
		return harness.ProjectRunners(id)
	}
	return []harness.ID{id}
}

// withEvidence adds the two readings a registration cannot give: whether the
// command resolves from this process, and when the channel last wrote a row.
func withEvidence(a ScopeArming, corpus string, observed float64) ScopeArming {
	a.Resolvable = ResolveNotRegistered
	if a.Registered {
		a.Resolvable = steerbin.Resolve(a.Command)
	}
	a.ObservedCorpus = corpus
	a.Observed = observed
	if corpus == "" {
		a.Observed = 0
	}
	return a
}

// MasterRuntimes reports each harness's registered master in the named scopes.
// It is the cheap read — two configuration files and a header line each — for a
// caller that needs the runtime posture without a full Collect.
func MasterRuntimes(scopes ...string) []MasterRuntime {
	out := []MasterRuntime{}
	for _, scope := range scopes {
		out = append(out, masterRuntimes(scope)...)
	}
	return out
}

// guardRegistrars are the harnesses a guard master can be registered in. The
// store is shared, so the registration is per harness and so is its stamp.
func guardRegistrars() []harness.Registrar {
	return []harness.Registrar{claude.Registrar{}, codex.Registrar{}, pi.Registrar{}, copilot.Registrar{}}
}

// sharesClaudeProject reports a harness whose project registration is Claude
// Code's own, so a project row for it would repeat Claude Code's. Where Claude
// Code is not installed it gets no rules row, so Copilot CLI keeps its own.
func sharesClaudeProject(id harness.ID, scope string) bool {
	if id != harness.Copilot || scope != harness.ProjectScope {
		return false
	}
	claudeCode, _ := harness.Get(harness.ClaudeCode)
	return claudeCode.Installed()
}

// repeatsClaudeProjectRunner reports a project runner row that would repeat
// Claude Code's: Copilot CLI's project registration is Claude Code's file, so its
// row is dropped wherever Claude Code is installed or that file registers the
// master (path). Only an unregistered project with Claude Code absent keeps it,
// so a Copilot-only machine is still offered arming.
func repeatsClaudeProjectRunner(id harness.ID, scope, path string) bool {
	if id != harness.Copilot || scope != harness.ProjectScope {
		return false
	}
	return path != "" || sharesClaudeProject(id, scope)
}

// runsProjectFile reports whether an installed agent runs row's registration.
// A Claude Code project file that registers a master also runs under Copilot
// CLI, whose own row repeatsClaudeProjectRunner drops, so it runs where either is
// installed. An unregistered file keeps Copilot's unarmed row instead.
func runsProjectFile(row MasterRuntime, scope string) bool {
	if row.Installed || row.Path == "" || row.Harness != string(harness.ClaudeCode) || scope != harness.ProjectScope {
		return row.Installed
	}
	copilotCLI, _ := harness.Get(harness.Copilot)
	return copilotCLI.Installed()
}

// masterRuntimes reads each harness's registered master in one scope and reports
// the runtime it carries. Every read fails soft: an unreadable configuration
// yields a not-registered row, never an error.
func masterRuntimes(scope string) []MasterRuntime {
	expected := guard.RuntimeDigest()
	store := storeMaster(scope)
	out := make([]MasterRuntime, 0, len(guardRegistrars()))
	for _, registrar := range guardRegistrars() {
		row := MasterRuntime{
			Harness:   string(registrar.Harness().ID),
			Scope:     scope,
			Expected:  expected,
			State:     MasterNotRegistered,
			Installed: registrar.Harness().Installed(),
		}
		path, err := registrar.RegisteredMasterPath(scope)
		if repeatsClaudeProjectRunner(registrar.Harness().ID, scope, path) {
			continue
		}
		if harness.Unlisted(registrar.Harness().ID) && (err != nil || path == "") {
			continue // an uninstalled optional harness appears only with a registration
		}
		if err != nil {
			out = append(out, row)
			continue
		}
		row.Path = path
		resolved := resolveRegistered(path, scope)
		row.Sources = compareStore(scope, resolved, "no registered guard runner")
		// With no registration in the global scope, a harness reads detached only while
		// another Steer registration of its own shows it was set up: a harness never set
		// up and one an uninstall removed read the same on disk, and neither is pushed.
		set := path != "" || scope != harness.GlobalScope || globallyRegistered(registrar.Harness().ID)
		detached := store != "" && set && runsProjectFile(row, scope) && !sameFilePath(resolved, store)
		if detached {
			// Both readings, because they choose different repairs: a registered
			// master can carry matching source while pointing elsewhere, and a
			// store master that already covers the store needs sync, not rebuild.
			row.Store, row.State = store, MasterDetached
			row.StoreSources = compareStore(scope, store, "")
			out = append(out, row)
			continue
		}
		if path == "" {
			out = append(out, row)
			continue
		}
		row.Trust = runnerTrust(registrar.Harness().ID, scope)
		row.Observed = newestFiring(filepath.Dir(resolved))
		stamp, ok := guard.ReadStamp(resolved)
		if !ok {
			row.State = MasterUnknown
			out = append(out, row)
			continue
		}
		row.Runtime, row.Version = stamp.Runtime, stamp.Version
		row.State = MasterStale
		if stamp.Runtime == expected {
			row.State = MasterCurrent
		}
		out = append(out, row)
	}
	return out
}

// resolveRegistered makes a registered master path absolute. A project registration
// names it relative to the repository root, so it resolves there first and against the
// working directory only when that file is absent.
func resolveRegistered(path, scope string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	master, err := claude.GetMasterHookPath(scope)
	if err != nil {
		return path
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(master)))
	resolved := filepath.Join(root, filepath.FromSlash(path))
	if _, err := os.Stat(resolved); err != nil {
		// A registration written from a subdirectory is relative to that directory.
		if abs, err := filepath.Abs(filepath.FromSlash(path)); err == nil {
			return abs
		}
	}
	return resolved
}

// sameFilePath compares two paths with their links resolved, so one directory reached
// by two spellings reads as one place.
func sameFilePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if real, err := filepath.EvalSymlinks(a); err == nil {
		a = real
	}
	if real, err := filepath.EvalSymlinks(b); err == nil {
		b = real
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// compareStore reads one master against the scope's guard store. absent is the
// reason to report when there is no master to compare, which is a separate
// answer from a comparison that found agreement. A store that cannot be named
// is unavailable, never empty.
func compareStore(scope, master, absent string) *claude.SourceComparison {
	if master == "" {
		return &claude.SourceComparison{State: claude.ComparisonNotApplicable, Reason: absent}
	}
	dir, err := claude.GetHooksDir(scope)
	if err != nil {
		return &claude.SourceComparison{
			MasterPath: master,
			State:      claude.ComparisonUnavailable,
			Reason:     err.Error(),
		}
	}
	c := claude.CompareMasterSources(dir, master)
	return &c
}

// storeMaster names the master a scope's store holds, "" when the store holds no
// guards, has no master file, or cannot be read. A store with guards and no
// master needs a rebuild, which the registered row's own state already names.
func storeMaster(scope string) string {
	hooks, err := claude.ListIndividualHooks(scope)
	if err != nil || len(hooks) == 0 {
		return ""
	}
	path, err := claude.GetMasterHookPath(scope)
	if err != nil {
		return ""
	}
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// CodexTrust reads a Codex registration's trust state: its approval when registered,
// and otherwise what the record search found.
func CodexTrust(a codex.Arming) string {
	if a.Registered && a.Approval != "" {
		return approvalTrust(a.Approval)
	}
	return trustState(harness.Codex, a.TrustStateKnown, a.TrustRecordPresent)
}

// approvalTrust maps a Codex approval state to its trust state.
func approvalTrust(approval string) string {
	switch approval {
	case codex.ApprovalApproved:
		return TrustApproved
	case codex.ApprovalDisabled:
		return TrustDisabled
	case codex.ApprovalHooksOff:
		return TrustHooksOff
	case codex.ApprovalModified:
		return TrustModified
	case codex.ApprovalMissing:
		return TrustMissing
	case codex.ApprovalUnverifiable:
		return TrustRecordPresent
	}
	return TrustUnknown
}

// runnerTrust reads a harness's approval of its registered guard runner: Codex's
// approval record, or whether Pi runs its guard extension. Any other harness that
// reviews hook trust reads as unknown.
func runnerTrust(id harness.ID, scope string) string {
	switch id {
	case harness.Codex:
		return CodexTrust(codex.MasterArming(scope, "."))
	case harness.Pi:
		path, err := pi.GuardBridgePath(scope, ".")
		if err != nil {
			return TrustUnknown
		}
		return PiTrust(scope, ".", path)
	}
	return trustState(id, false, false)
}

// PiTrust reads which bytes of the extension at path Pi's newest session start ran:
// approved for the current bytes, modified for earlier bytes, missing for none. A Pi
// process that imported earlier and never ran /reload is invisible to it. A project Pi's
// trust file declines is disabled; an older bridge or unreadable records are unknown.
func PiTrust(scope, cwd, path string) string {
	switch pi.RunningOf(scope, cwd, path) {
	case pi.RunningCurrent:
		return TrustApproved
	case pi.RunningEarlier:
		return TrustModified
	case pi.RunningNone:
		return TrustMissing
	case pi.RunningDeclined:
		return TrustDisabled
	}
	return TrustUnknown
}

// newestFiring is the epoch second of the last block the audit log beside a
// registered master recorded, 0 when the log holds none. The log records blocks
// only, so a master that has allowed every call reads as never observed.
func newestFiring(dir string) float64 {
	firings, present := mine.LoadFirings(dir)
	if !present {
		return 0
	}
	newest := 0.0
	for _, f := range firings {
		if f.TS > newest {
			newest = f.TS
		}
	}
	return newest
}

// trustState reports a registration's trust from a record search alone. A harness that
// never reviews hook trust is not-applicable.
func trustState(id harness.ID, known, present bool) string {
	h, ok := harness.Get(id)
	if !ok || !h.Capabilities.TrustReview {
		return TrustNotApplicable
	}
	switch {
	case !known:
		return TrustUnknown
	case present:
		return TrustRecordPresent
	default:
		return TrustMissing
	}
}

// telemetry counts each corpus and splits the session, firing and check block
// counts per harness. blocks is checkBlocks' count per harness.
func telemetry(ev mine.EvidenceSet, blocks map[string]int) Telemetry {
	firings := auditedFirings(ev.Firings)
	t := Telemetry{
		ReviewChains:     len(ev.Chains),
		AuditFirings:     len(firings),
		SessionSnapshots: len(ev.Sessions),
		Harnesses:        []HarnessTelemetry{},
	}
	if t.AuditFirings == 0 {
		t.AuditFirings = auditFirings()
	}
	rows := map[string]*HarnessTelemetry{}
	row := func(id string) *HarnessTelemetry {
		r, ok := rows[id]
		if !ok {
			r = &HarnessTelemetry{Harness: id}
			rows[id] = r
		}
		return r
	}
	for _, h := range harness.All() {
		row(string(h.ID))
	}
	for _, u := range ev.Sessions {
		row(u.Harness).Sessions++
	}
	for _, f := range firings {
		row(f.Harness).Firings++
	}
	for id, n := range blocks {
		row(id).CheckBlocks += n
		t.CheckBlocks += n
	}
	for _, ch := range ev.Chains {
		if ch.HarnessKnown {
			row(ch.Harness).Chains++
		}
	}
	for _, h := range harness.All() {
		r := *row(string(h.ID))
		if harness.Unlisted(h.ID) && r == (HarnessTelemetry{Harness: r.Harness}) {
			continue // an uninstalled optional harness appears only with evidence
		}
		t.Harnesses = append(t.Harnesses, r)
	}
	return t
}

// auditedFirings drops the blocks of a guard Steer ships whose blocks stay out of
// the firing audit, which no audit step reads.
func auditedFirings(firings []mine.Firing) []mine.Firing {
	var out []mine.Firing
	for _, f := range firings {
		if !policy.Unaudited(f.HookID) {
			out = append(out, f)
		}
	}
	return out
}

// auditFirings counts the block decisions the global master hook logged. The log
// sits beside the master that wrote it, so this reads beside the REGISTERED
// master: a migrated machine holds a log at both paths, and the one being
// appended to is the one the harness invokes. It falls back to the resolved
// store when no harness registers a master. A missing log reads as zero.
func auditFirings() int {
	for _, registrar := range guardRegistrars() {
		path, err := registrar.RegisteredMasterPath(claude.GlobalScope)
		if err != nil || path == "" {
			continue
		}
		return countBlockRows(filepath.Join(filepath.Dir(path), claude.AuditLogName))
	}
	dir, err := claude.GetHooksDir(claude.GlobalScope)
	if err != nil {
		return 0
	}
	return countBlockRows(filepath.Join(dir, claude.AuditLogName))
}

// checkBlocks counts the check.sh Stop blocks in this machine's live check state
// per harness, less the ones an exclusion retires. Unreadable state counts zero.
func checkBlocks() map[string]int {
	live, _ := checks.ReadLiveEvidence()
	var retired map[string]adjudication.Exclusion
	if entries, err := adjudication.LoadExclusions(adjudication.Dir()); err == nil {
		retired = adjudication.ExcludedRuns(entries)
	}
	return countBlocks(live.Runs, retired)
}

func countBlocks(runs []checks.OracleRun, retired map[string]adjudication.Exclusion) map[string]int {
	out := map[string]int{}
	for _, r := range runs {
		if _, excluded := retired[r.RunID]; checks.IsStopBlock(r) && !excluded {
			out[r.Harness]++
		}
	}
	return out
}

// corpusRows carries the cadence corpus sweep into the snapshot, adding the path
// each corpus lives at so a reader knows where to look.
func corpusRows(rows []cadence.CorpusStatus, opts Options) []CorpusRow {
	// Keys match the corpus names cadence.Refresh emits. review-findings lives at
	// the gate state dir (the ledger shards).
	paths := map[string]string{
		"review-findings":     opts.GateStateDir,
		"transcript-friction": sessions.StateDir(),
	}
	out := make([]CorpusRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, CorpusRow{
			Corpus:  r.Corpus,
			Present: r.Present,
			Size:    r.Size,
			Path:    paths[r.Corpus],

			RefreshedAt: r.RefreshedAt,
			Fix:         r.Fix,
		})
	}
	return out
}

// dedupeStoreProblems keeps one row per scope, in scope order. Several readers
// open the same store, and one bad manifest is one problem.
func dedupeStoreProblems(in []StoreProblem) []StoreProblem {
	out := make([]StoreProblem, 0, len(in))
	seen := map[string]struct{}{}
	for _, p := range in {
		if _, ok := seen[p.Scope]; ok {
			continue
		}
		seen[p.Scope] = struct{}{}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scope < out[j].Scope })
	return out
}

// collectHooks reads the registered managed hooks in a scope. A missing manifest
// yields an empty list; a manifest the reader refuses yields a store problem, so
// a refused store never reads as a store with no guards.
func collectHooks(scope string) ([]HookInfo, []StoreProblem) {
	manifest, err := claude.LoadManifest(scope)
	if err != nil {
		return []HookInfo{}, []StoreProblem{{Scope: scope, Error: err.Error()}}
	}
	if manifest == nil {
		return []HookInfo{}, nil
	}
	out := make([]HookInfo, 0, len(manifest.Hooks))
	for name, entry := range manifest.Hooks {
		source := entry.Source
		if source == "" {
			source = "manual"
		}
		row := HookInfo{
			Name:   name,
			Scope:  scope,
			Source: source,
			Rule:   entry.Rule,
		}
		if receipt, ok := evidence.GuardFixtureReceipt(scope, name); ok {
			row.Fixtures = &receipt
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// legacyTeamLockfileName is the lockfile `steer team` wrote at the repository
// root; Steer no longer reads it.
const legacyTeamLockfileName = "steer-team.lock.json"

// legacyTeamLockfile returns the path of a team lockfile left in repoRoot, or "".
func legacyTeamLockfile(repoRoot string) string {
	if repoRoot == "" {
		return ""
	}
	path := filepath.Join(repoRoot, legacyTeamLockfileName)
	if _, err := os.Lstat(path); err != nil {
		return ""
	}
	return path
}

// markUnread sets each candidate row's unread reading against the mark the last
// /steer-report pass left.
func markUnread(rows []cadence.Candidate, marks cadence.ReadMarks) []cadence.Candidate {
	out := make([]cadence.Candidate, len(rows))
	for i, c := range rows {
		unread := cadence.Unread(c, marks)
		c.Unread = &unread
		out[i] = c
	}
	return out
}
