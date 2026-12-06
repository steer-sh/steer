// Package resolve reconciles the self-reported ledger for rows that owe one, joining
// this machine's shard to the harnesses' transcripts. The join engine is
// harness-neutral: a Harvest supplies the ledgers, and only a harvest knows a
// transcript format.
package resolve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/steer-sh/steer-cli/internal/gate"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/jsonl"
)

// The resolver rules only on rows whose transcript is local, and its neighbour scans
// (denyTSFor, chainEndTS) are valid only within one machine's stream. It is idempotent;
// run it whenever the numbers should be current.

const (
	// ledgerRequiredTS is when the ledger became mandatory; a deny before it required
	// no ledger. ledgerRoundTS is when the round marker entered the template;
	// ledgerChainTS is when the ledger's unit became the chain.
	ledgerRequiredTS = 1785700359
	ledgerRoundTS    = 1786301489
	ledgerChainTS    = 1787541947

	// backupKeep is how many shard backups a rewrite leaves beside the shard.
	backupKeep = 10

	// rescanAfter is how long an --if-due run waits after an applied scan before it
	// harvests again when no row is new and no deadline has passed.
	rescanAfter = 600 // seconds
)

// BackfillOptions are the resolver's flags. Rejoin also re-judges the links the
// resolver made, and implies Reresolve.
type BackfillOptions struct {
	Apply     bool
	IfDue     bool
	Quiet     bool
	Reresolve bool
	Rejoin    bool
}

// resolverRow is one adjudication row, kept as a map because the schema is append-only
// across two writers and read by key.
type resolverRow = map[string]any

// LedgerMsg is one real ledger a harvest found in a transcript.
type LedgerMsg struct {
	// When is the epoch second the agent wrote it.
	When float64
	// Key is the thread the ledger answers for: the root session, or a subagent
	// thread where the harness gates inside one. It joins to a row's own key.
	Key string
	// Path is the transcript file, kept for the operator, not for the join.
	Path string
	Text string
	// block is the byte offset in the message where Text begins, set only on a block
	// a chain or round join cut from a message.
	block *int
}

// Harvest returns every ledger one harness's transcripts hold. Only a harvest knows a
// transcript format; the join below reads none.
type Harvest func() []LedgerMsg

// Result is what one resolve did, for a caller that is not a process. The narration
// on `out` is the operator's account of the run; this is the same run's outcome in
// fields, so a caller with no terminal to print to does not have to read its own
// prose back.
type Result struct {
	// Changed counts the rows the resolve stamped. A dry run counts what it would
	// have stamped and writes none.
	Changed int
	// Read, Missed and NoReader split the waiting rows this run resolved: a ledger
	// found, a join's miss, and a no-reader stamp (MissNoReader) by recorded
	// harness. A row reresolve or rejoin reopened was not waiting and is in none.
	Read, Missed int
	NoReader     map[string]int
	// Locked reports that another resolve held the lock, so this one did nothing.
	// The turn-end hook runs the same engine, so a hand-started run meets it.
	Locked bool
	// Err is a write that failed. The resolve fails open: the shard is whatever it
	// was, and the backup beside it is intact.
	Err error
}

// RunBackfill resolves the local shard against every harvest, optionally rewriting it,
// and returns a process exit code (always 0 — the resolver fails open). now supplies
// the wall clock (nil uses time.Now).
func RunBackfill(cfg gate.Config, harvests []Harvest, opts BackfillOptions, out io.Writer, now func() float64) int {
	Backfill(cfg, harvests, opts, out, now)
	return 0
}

// Backfill is the same run, reported in fields. RunBackfill wraps it, so the two
// can never resolve differently.
func Backfill(cfg gate.Config, harvests []Harvest, opts BackfillOptions, out io.Writer, now func() float64) Result {
	r := &resolver{cfg: cfg, harvests: harvests, quiet: opts.Quiet, out: out, now: now}
	if r.now == nil {
		r.now = func() float64 { return float64(time.Now().Unix()) }
	}
	log := cfg.LogFile()
	if _, err := os.Stat(log); err != nil {
		r.say("no log at %s", log)
		return Result{}
	}
	// The whole run holds the resolver lock, so its snapshot is still the shard's prefix
	// when it writes. A preview writes nothing, so a lock that cannot open does not stop it.
	release, held, err := gate.TryLockFile(r.lockPath())
	switch {
	case err != nil && opts.Apply:
		r.say("cannot lock the resolver: %v", err)
		return Result{Err: err}
	case err == nil && !held:
		r.say("another resolver run holds the lock")
		return Result{Locked: true}
	case err == nil:
		defer release()
	}
	// Taken before the log is read, so a row appended after the read is newer than the
	// scan the record names.
	started := r.now()
	lines, err := r.readLog(opts.Apply)
	if err != nil {
		r.say("cannot lock the ledger: %v", err)
		return Result{Err: err}
	}
	seen := len(lines)
	rows := make([]resolverRow, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if row := DecodeRow(line); row != nil {
			rows = append(rows, row)
		}
	}
	if opts.Reresolve || opts.Rejoin {
		r.reopen(rows)
	}
	if opts.Rejoin {
		r.rejoin(rows)
	}
	if opts.IfDue && !r.pending(rows) {
		r.say("nothing due")
		return Result{}
	}
	res := r.resolveAndWrite(rows, seen, opts.Apply)
	if opts.Apply && res.Err == nil {
		r.recordScan(started)
	}
	return res
}

func (r *resolver) scanPath() string { return filepath.Join(r.cfg.StateDir, "backfill.scanned") }

// lastScan is when the last applied scan started, or ok=false when none is recorded.
func (r *resolver) lastScan() (float64, bool) {
	if r.cfg.StateDir == "" {
		return 0, false
	}
	data, err := os.ReadFile(r.scanPath())
	if err != nil {
		return 0, false
	}
	ts, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	return ts, err == nil
}

// recordScan notes an applied scan's start. A failed write leaves --if-due scanning on
// every due turn, as it did before the record existed.
func (r *resolver) recordScan(ts float64) {
	if r.cfg.StateDir == "" {
		return
	}
	os.WriteFile(r.scanPath(), []byte(strconv.FormatInt(int64(ts), 10)), 0o644)
}

type resolver struct {
	cfg      gate.Config
	harvests []Harvest
	quiet    bool
	out      io.Writer
	now      func() float64
}

// allLedgers runs every harvest and orders the union, so the result does not depend on
// which harness was read first.
func (r *resolver) allLedgers() []LedgerMsg {
	var out []LedgerMsg
	for _, harvest := range r.harvests {
		out = append(out, harvest()...)
	}
	SortLedgers(out)
	return out
}

// SortLedgers orders a harvest by (when, key, path, text). A harvest calls it so its
// own output is stable on its own; RunBackfill calls it again over the union.
func SortLedgers(msgs []LedgerMsg) {
	sort.Slice(msgs, func(i, j int) bool {
		a, b := msgs[i], msgs[j]
		if a.When != b.When {
			return a.When < b.When
		}
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Text < b.Text
	})
}

func (r *resolver) say(format string, args ...any) {
	if r.quiet || r.out == nil {
		return
	}
	fmt.Fprintf(r.out, format+"\n", args...)
}

func (r *resolver) staleAfter() float64 { return r.cfg.StaleAfter.Seconds() }

// spanFor bounds how long after a deny a ledger of each join type may still be claimed.
func (r *resolver) spanFor(join string) float64 {
	switch join {
	case "chain":
		return 8 * r.staleAfter()
	case "round":
		return 4 * r.staleAfter()
	default:
		return r.staleAfter()
	}
}

func (r *resolver) lockPath() string { return filepath.Join(r.cfg.StateDir, "backfill.lock") }

// readLog reads the shard's whole lines under its lock. A run that will rewrite the
// shard needs the lock; a preview reads without it when the lock is busy. An
// unterminated last line that is not valid JSON may be an unlocked append still being
// written, so it is left past the snapshot, where writeRows carries it as its own line.
func (r *resolver) readLog(apply bool) ([]string, error) {
	release, err := gate.LockLog(r.cfg)
	if err != nil {
		if apply {
			return nil, err
		}
		return wholeLines(r.cfg.LogFile()), nil
	}
	defer release()
	return wholeLines(r.cfg.LogFile()), nil
}

// wholeLines returns the lines of the file at path up to snapshotEnd.
func wholeLines(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return splitLines(string(data[:snapshotEnd(data)]))
}

// snapshotEnd is how much of the shard's bytes a resolver run takes as read: through the
// last newline, and an unterminated last line too when it is valid JSON.
func snapshotEnd(data []byte) int {
	end := bytes.LastIndexByte(data, '\n') + 1
	if rest := bytes.TrimSpace(data[end:]); len(rest) > 0 && json.Valid(rest) {
		return len(data)
	}
	return end
}

// ExpectsLedger reports whether a row demanded a ledger: every retry, every NITPICK-only
// round, and a cap whose terminal review reached the agent. Findings written as prose
// score zero slots and are counted by reviews_off_format, which a cap with no review at
// all never carries.
func ExpectsLedger(row map[string]any) bool {
	switch pyStr(row["phase"]) {
	case "retry", gate.PhaseNitpick:
		return true
	case "cap":
		n, _ := pyInt(row["finding_slots"])
		off, _ := pyInt(row["reviews_off_format"])
		return n > 0 || off > 0
	}
	return false
}

// anchorTS is when the findings this row's ledger answers were handed to the agent. A
// cap or nitpick row IS that moment; a retry row answers the deny before it.
func anchorTS(rows []resolverRow, i int) (float64, bool) {
	if phase := pyStr(rows[i]["phase"]); phase == "cap" || phase == gate.PhaseNitpick {
		return pyNum(rows[i]["ts"])
	}
	return denyTSFor(rows, i)
}

// denyTSFor is the deny this retry answers: deny_ts if the row carries it, else the
// nearest preceding deny row.
func denyTSFor(rows []resolverRow, i int) (float64, bool) {
	if v, ok := pyNum(rows[i]["deny_ts"]); ok && v != 0 {
		return v, true
	}
	for j := i - 1; j >= 0; j-- {
		if pyStr(rows[j]["phase"]) == "deny" {
			return pyNum(rows[j]["ts"])
		}
	}
	return 0, false
}

// chainEndTS is when this row's chain stops being the live one. A non-review or clean
// phase is not a chain start and bounds nothing. One thread can interleave two
// repositories' chains, so a row of another named repository bounds nothing either; an
// unnamed repository on either side still bounds.
func (x *chainIndex) chainEndTS(i int, session string, firing int) float64 {
	repo := pyStr(x.rows[i]["repo"])
	starts := x.starts
	if session != "" {
		starts = x.keyStarts[session]
	}
	for _, j := range starts[sort.SearchInts(starts, i+1):] {
		row := x.rows[j]
		if other := pyStr(row["repo"]); repo != "" && other != "" && other != repo {
			continue
		}
		f, _ := pyInt(row["firing"])
		if f == 1 || f == firing {
			if ts, ok := pyNum(row["ts"]); ok {
				return ts
			}
			return math.Inf(1)
		}
	}
	return math.Inf(1)
}

// joinKey is the thread a row's ledger was written in. A harness that gates inside a
// subagent stamps thread_id, and two threads of one session share a session_id — so
// keying on the session alone would let one thread claim the other's ledger.
func joinKey(row resolverRow) string {
	if thread := pyStr(row["thread_id"]); thread != "" {
		return thread
	}
	return pyStr(row["session_id"])
}

// chainIDs numbers the chain each row belongs to, or -1 for a non-review row. A chain
// is a run within one thread and repository, opened by a deny, clean or nitpick row at firing 1;
// the gate keys its pending state on the actor and the repository, so one thread can
// interleave the rounds of two repositories' chains.
func chainIDs(rows []resolverRow) []int {
	ids := make([]int, len(rows))
	current := map[string]int{}
	for i, row := range rows {
		ids[i] = -1
		phase := pyStr(row["phase"])
		if gate.NonReviewPhases[phase] {
			continue
		}
		stream := joinKey(row) + "\x00" + pyStr(row["repo"])
		f, _ := pyInt(row["firing"])
		id, ok := current[stream]
		if !ok || ((phase == "deny" || phase == "clean" || phase == gate.PhaseNitpick) && f <= 1) {
			id = i
			current[stream] = id
		}
		ids[i] = id
	}
	return ids
}

// chainIndex is the chain facts of one reading of the rows: the chain of each row,
// what each chain's rows carry, and the rows that can end a chain. Every row of a
// chain shares one thread key, so a fact of a chain is a fact of that key.
type chainIndex struct {
	rows      []resolverRow
	ids       []int
	chains    map[int]*chainFacts
	byKey     map[string][]int // the chains of each thread key
	starts    []int            // rows that can end an earlier chain: review phases other than clean
	keyStarts map[string][]int // starts by thread key
}

// chainFacts is what the rows of one chain carry.
type chainFacts struct {
	firings  map[int]bool
	subjects map[string]bool // every subject a row carries
	timed    map[string]bool // the subjects of rows that carry a ts
	start    float64         // the earliest and latest ts of its rows, once timed is set
	end      float64
	handed   bool // a deny, cap or nitpick row: the chain was handed findings and owes a ledger
}

func newChainIndex(rows []resolverRow) *chainIndex {
	x := &chainIndex{rows: rows, ids: chainIDs(rows), chains: map[int]*chainFacts{},
		byKey: map[string][]int{}, keyStarts: map[string][]int{}}
	for j, row := range rows {
		id := x.ids[j]
		c := x.chains[id]
		if c == nil {
			c = &chainFacts{firings: map[int]bool{}, subjects: map[string]bool{}, timed: map[string]bool{}}
			x.chains[id] = c
			if id >= 0 {
				x.byKey[joinKey(row)] = append(x.byKey[joinKey(row)], id)
			}
		}
		n, _ := pyInt(row["firing"])
		c.firings[n] = true
		if id < 0 {
			continue
		}
		phase := pyStr(row["phase"])
		if phase != "clean" {
			x.starts = append(x.starts, j)
			x.keyStarts[joinKey(row)] = append(x.keyStarts[joinKey(row)], j)
		}
		if phase == "deny" || phase == "cap" || phase == gate.PhaseNitpick {
			c.handed = true
		}
		subject := pyStr(row["subject"])
		if subject != "" {
			c.subjects[subject] = true
		}
		ts, ok := pyNum(row["ts"])
		if !ok {
			continue
		}
		if len(c.timed) == 0 {
			c.start, c.end = ts, ts
		} else {
			c.start, c.end = math.Min(c.start, ts), math.Max(c.end, ts)
		}
		c.timed[subject] = true
	}
	return x
}

// subjects is every subject the rows of chain id carry. Each row stamps the message of
// its own attempt, and the header the agent copies comes from a deny, so a chain whose
// message changed between rounds answers to each of them. A non-review row has none.
func (x *chainIndex) subjects(id int) map[string]bool {
	if id < 0 {
		return nil
	}
	return x.chains[id].subjects
}

// nameOwner returns the one chain of thread key that carries subject name, was handed
// findings, and could still claim a ledger written at when. ok is false when none or
// several do: a name that two chains share identifies neither. A chain of clean rows
// was handed no findings, so it owes no ledger and shares no name.
func (r *resolver) nameOwner(x *chainIndex, key, name string, when float64) (int, bool) {
	owner, n := -1, 0
	for _, id := range x.byKey[key] {
		c := x.chains[id]
		if !c.handed || !c.timed[name] {
			continue
		}
		if c.start <= when && when <= c.end+r.spanFor("chain") {
			owner, n = id, n+1
		}
	}
	return owner, n == 1
}

// handedChains is the set of chains of thread key that were handed findings.
func (x *chainIndex) handedChains(key string) map[int]bool {
	out := map[int]bool{}
	for _, id := range x.byKey[key] {
		if x.chains[id].handed {
			out[id] = true
		}
	}
	return out
}

// namesAHandedChain reports whether a chain of thread key that was handed findings
// carries subject name.
func (x *chainIndex) namesAHandedChain(key, name string) bool {
	for _, id := range x.byKey[key] {
		if c := x.chains[id]; c.handed && c.subjects[name] {
			return true
		}
	}
	return false
}

// placeholderOnly reports whether every subject a chain carries is a placeholder, so
// the chain has no known subject.
func placeholderOnly(subjects map[string]bool) bool {
	for s := range subjects {
		if !gate.PlaceholderSubject(s) {
			return false
		}
	}
	return len(subjects) > 0
}

// joinFor is the join a row takes by its era, and so the span its miss waits out.
func joinFor(row resolverRow, denyTS float64) string {
	firing, ok := pyInt(row["firing"])
	switch {
	case ok && firing != 0 && denyTS >= ledgerChainTS:
		return "chain"
	case ok && firing != 0 && denyTS >= ledgerRoundTS:
		return "round"
	}
	return "window"
}

// Why a row's ledger was not found, stamped on a miss as ledger_miss. Each names the
// furthest a candidate got: missRank orders them, and a miss keeps the highest.
const (
	MissNoLedger         = "no-ledger"         // no harvested ledger (header and verdict bullet) in the thread within the span
	MissNoHeader         = "no-header"         // ledgers, but no chain-ledger header and no round header for this round
	MissNoRound          = "no-round"          // ledgers, but none names this round
	MissNoSection        = "no-section"        // chain ledgers, but none has a section for this round
	MissPastBound        = "past-bound"        // this round's ledger landed after the next chain started
	MissSubjectUnmatched = "subject-unmatched" // the header's subject is on no row of this chain
	MissSubjectShared    = "subject-shared"    // the header's subject does not name this chain alone
	MissRoundShared      = "round-shared"      // one message has two blocks for this round
	MissRoundsUnmatched  = "rounds-unmatched"  // the message names a round this chain never fired
	MissIDConflict       = "id-conflict"       // the header's chain ID is another chain's
	MissEmptyRound       = "empty-round"       // a ledger names this round but has no verdict bullet under it
)

// MissNoReader is stamped instead of a join's miss on a row whose harness writes no
// transcript a harvest reads (harness.Capabilities.Transcripts), so nothing was
// searched; `--reresolve` re-examines it once a harvest reads that harness.
const MissNoReader = gate.LedgerMissNoReader

// unharvested reports a row whose recorded harness Steer reads no transcripts of. A
// row with no harness, or one the registry does not name, keeps the joins.
func unharvested(row resolverRow) bool {
	entry, ok := harness.Get(harness.ID(pyStr(row["harness"])))
	return ok && !entry.Capabilities.Transcripts
}

var missRank = map[string]int{
	MissNoLedger: 0, MissNoHeader: 1, MissNoRound: 1, MissNoSection: 2, MissEmptyRound: 3, MissPastBound: 3,
	MissSubjectUnmatched: 4, MissRoundsUnmatched: 4, MissSubjectShared: 5, MissRoundShared: 5,
	MissIDConflict: 6,
}

type missWhy string

func (m *missWhy) note(why string) {
	if missRank[why] > missRank[string(*m)] {
		*m = missWhy(why)
	}
}

// ledgerQuery is the row a ledger is picked for and the ledgers it is picked from.
type ledgerQuery struct {
	idx     *chainIndex
	i       int
	session string
	firing  int
	denyTS  float64
	ledgers []LedgerMsg
}

// pickLedger returns the ledger answering row i and how it was joined: "chain",
// "round" or "window". A miss returns (nil, join, why), why being a Miss* reason.
func (r *resolver) pickLedger(idx *chainIndex, i int, denyTS float64, ledgers []LedgerMsg) (*LedgerMsg, string, string) {
	row := idx.rows[i]
	firing, _ := pyInt(row["firing"])
	q := ledgerQuery{idx: idx, i: i, session: joinKey(row), firing: firing, denyTS: denyTS, ledgers: ledgers}
	join := joinFor(row, denyTS)
	why := missWhy(MissNoLedger)

	switch join {
	case "chain":
		if cand, got := r.chainJoin(q, &why); cand != nil {
			return cand, got, ""
		}
	case "round":
		if cand := r.roundJoin(q, &why); cand != nil {
			return cand, "round", ""
		}
	default:
		if cand := q.inWindow(r.spanFor("window")); len(cand) > 0 {
			return &cand[len(cand)-1], "window", ""
		}
	}
	return nil, join, string(why)
}

// inWindow is every ledger of the row's thread written within span of its deny; a row
// with no thread takes every thread's.
func (q ledgerQuery) inWindow(span float64) []LedgerMsg {
	var out []LedgerMsg
	for _, x := range q.ledgers {
		if q.denyTS <= x.When && x.When <= q.denyTS+span && (q.session == "" || x.Key == q.session) {
			out = append(out, x)
		}
	}
	return out
}

// answered is the latest candidate whose text for this round holds a verdict bullet,
// the test the Stop backstop applies; a round under "(see above)" adjudicated nothing,
// so a list of only such rounds is no list and the next join is tried. An empty block
// is dropped only here, after it has counted toward the refusals that choose among
// one message's blocks.
func (q ledgerQuery) answered(cands []LedgerMsg, sections bool, why *missWhy) *LedgerMsg {
	for k := len(cands) - 1; k >= 0; k-- {
		text := cands[k].Text
		if sections {
			text = gate.LedgerSection(text, q.firing)
		}
		if gate.HasLedgerLine(text) {
			return &cands[k]
		}
		why.note(MissEmptyRound)
	}
	return nil
}

// roundLedgers is every per-round block naming this round inside the bound. A message
// with two blocks for the round answered two chains at once, and one naming a round
// this chain never fired counted attempts the gate kept as separate chains: neither
// names this chain.
func (r *resolver) roundLedgers(q ledgerQuery, bound float64, why *missWhy) []LedgerMsg {
	firings := q.idx.chains[q.idx.ids[q.i]].firings
	var mine []LedgerMsg
	for _, x := range q.inWindow(r.spanFor("round")) {
		var hits []string
		at := 0
		starts := gate.RoundBlockStarts(x.Text)
		foreign := false
		for k, block := range gate.RoundBlocks(x.Text) {
			n, ok := gate.LedgerRound(block)
			if ok && n == q.firing {
				hits = append(hits, block)
				at = starts[k]
			}
			if ok && !firings[n] {
				foreign = true
			}
		}
		switch {
		case len(hits) == 0:
		case len(hits) > 1:
			why.note(MissRoundShared)
		case foreign:
			why.note(MissRoundsUnmatched)
		case x.When < bound:
			mine = append(mine, LedgerMsg{When: x.When, Key: x.Key, Path: x.Path, Text: hits[0], block: &at})
		default:
			why.note(MissPastBound)
		}
	}
	return mine
}

// roundJoin is the ledger a round-era row takes: a per-round block inside its chain's
// bound.
func (r *resolver) roundJoin(q ledgerQuery, why *missWhy) *LedgerMsg {
	if len(q.inWindow(r.spanFor("round"))) > 0 {
		why.note(MissNoRound)
	}
	return q.answered(r.roundLedgers(q, q.idx.chainEndTS(q.i, q.session, q.firing), why), false, why)
}

// chainJoin is the ledger a chain-era row takes and its join: a chain block named by
// the chain's ID or subject, else an unnamed one inside the bound, else a per-round
// block.
func (r *resolver) chainJoin(q ledgerQuery, why *missWhy) (*LedgerMsg, string) {
	row := q.idx.rows[q.i]
	id := q.idx.ids[q.i]
	bound := q.idx.chainEndTS(q.i, q.session, q.firing)
	subjects := q.idx.subjects(id)
	chainID := strings.ToLower(pyStr(row["chain_id"]))
	var named, bounded []LedgerMsg
	cands := q.inWindow(r.spanFor("chain"))
	if len(cands) > 0 {
		why.note(MissNoHeader)
	}
	for _, x := range cands {
		starts := gate.ChainBlockStarts(x.Text)
		for k, block := range gate.ChainBlocks(x.Text) {
			if !gate.LedgerRounds(block)[q.firing] {
				why.note(MissNoSection)
				continue
			}
			cand := LedgerMsg{When: x.When, Key: x.Key, Path: x.Path, Text: block, block: &starts[k]}
			// A chain ID names one chain outright. A header without one falls to the
			// subject below; a header with one never answers a chain that has none.
			if blockID := gate.BlockChainID(block); blockID != "" {
				if blockID == chainID {
					named = append(named, cand)
				} else {
					why.note(MissIDConflict)
				}
				continue
			}
			got := gate.BlockSubject(block)
			switch {
			case got == "" || len(subjects) == 0:
			case !subjects[got]:
				// A chain with only a placeholder has no subject to contradict, so a
				// block naming no other chain of the thread is unnamed and takes the
				// bound. A git row's window spans every session and keeps the refusal.
				if q.session == "" || !placeholderOnly(subjects) || q.idx.namesAHandedChain(q.session, got) {
					why.note(MissSubjectUnmatched)
					continue
				}
			case q.session != "":
				// A name lets a block past the bound, so it must name exactly one
				// chain. A row with no thread gets no name: its window spans every
				// session, and the git channel stamps one subject on every commit.
				if owner, ok := r.nameOwner(q.idx, q.session, got, x.When); ok && owner == id {
					named = append(named, cand)
				} else {
					why.note(MissSubjectShared)
				}
				continue
			}
			if x.When < bound {
				bounded = append(bounded, cand)
			} else {
				why.note(MissPastBound)
			}
		}
	}
	if cand := q.answered(named, true, why); cand != nil {
		return cand, "chain"
	}
	if cand := q.answered(bounded, true, why); cand != nil {
		return cand, "chain"
	}
	if cand := q.answered(r.roundLedgers(q, bound, why), false, why); cand != nil {
		return cand, "round"
	}
	return nil, ""
}

// pending reports whether an --if-due run should harvest: some row is unresolved, its
// ledger has had time to land, and the last applied scan cannot have seen what this
// one would. It reads only the log and the scan record, so the transcript scan is
// skipped on the ordinary turn.
func (r *resolver) pending(rows []resolverRow) bool {
	now := r.now()
	last, scanned := r.lastScan()
	for i, row := range rows {
		if !ExpectsLedger(row) || pyTruthy(row["ledger_found"]) || pyTruthy(row["backfilled"]) {
			continue
		}
		denyTS, ok := anchorTS(rows, i)
		if !ok || now < denyTS+gate.LedgerGrace {
			continue
		}
		if !scanned || now-last >= rescanAfter {
			return true
		}
		if ts, ok := pyNum(row["ts"]); ok && ts >= last {
			return true
		}
		// A scan inside the grace may predate the ledger, which usually lands then.
		if last < denyTS+gate.LedgerGrace {
			return true
		}
		if deadline := denyTS + r.spanFor(joinFor(row, denyTS)); last < deadline && deadline <= now {
			return true
		}
	}
	return false
}

// reopen clears the resolved-miss stamp so a stamped miss is examined again. The marker
// is stripped before the log is written.
func (r *resolver) reopen(rows []resolverRow) {
	n := 0
	for _, row := range rows {
		found, hasFound := row["ledger_found"]
		b, isBool := found.(bool)
		isFalse := hasFound && isBool && !b
		if isFalse && pyTruthy(row["backfilled"]) {
			row["_recheck"] = true
			delete(row, "backfilled")
			n++
		}
	}
	r.say("reopened %d stamped miss(es)", n)
}

// linkFields are the fields a resolver link writes, so the fields a rejoin clears.
var linkFields = []string{"ledger_found", "backfilled", "ledger_join", "ledger_round", "ledger_ts",
	"ledger_block", "ledger_miss", "concerns", "concerns_total", "self_reported_accepted", "self_reported_rejected"}

// rejoin clears every link the resolver made so the current rules judge it again. A
// hook-time capture has no ledger_ts and is left alone. The cleared link is kept under
// _rejoin, and restoreLink puts it back when the rerun cannot judge it.
func (r *resolver) rejoin(rows []resolverRow) {
	n := 0
	for _, row := range rows {
		if !ExpectsLedger(row) || !pyTruthy(row["ledger_found"]) {
			continue
		}
		if _, ok := pyNum(row["ledger_ts"]); !ok {
			continue
		}
		kept := map[string]any{}
		for _, k := range linkFields {
			if v, ok := row[k]; ok {
				kept[k] = v
				delete(row, k)
			}
		}
		row["_rejoin"] = kept
		n++
	}
	r.say("reopened %d resolver link(s)", n)
}

// restoreLink puts back the link rejoin cleared, verbatim. It reports false for a row
// rejoin did not clear.
func restoreLink(row resolverRow) bool {
	kept, ok := row["_rejoin"].(map[string]any)
	if !ok {
		return false
	}
	for _, k := range linkFields {
		delete(row, k)
	}
	for k, v := range kept {
		row[k] = v
	}
	delete(row, "_rejoin")
	return true
}

// sameLink reports whether a rejoined row carries the link rejoin cleared, field for
// field, compared as JSON so a decoded row and a fresh parse agree.
func sameLink(row resolverRow) bool {
	kept, ok := row["_rejoin"].(map[string]any)
	if !ok {
		return false
	}
	pick := func(m map[string]any) string {
		fields := make([]any, 0, len(linkFields))
		for _, k := range linkFields {
			v := m[k]
			if n, ok := pyNum(v); ok {
				v = n
			}
			fields = append(fields, v)
		}
		// A fresh link holds structs, whose fields marshal in declaration order, and a
		// decoded one holds maps, whose keys marshal sorted. Decoding into any and
		// marshalling again turns both into maps and respells json.Number values.
		data, _ := json.Marshal(fields)
		var v any
		json.Unmarshal(data, &v)
		canon, _ := json.Marshal(v)
		return string(canon)
	}
	return pick(kept) == pick(row)
}

func (r *resolver) resolveAndWrite(rows []resolverRow, seenLines int, apply bool) Result {
	ledgers := r.allLedgers()
	r.say("%d rows, %d ledgers found across transcripts\n", len(rows), len(ledgers))

	changed := 0
	var read, missed int
	var noReader map[string]int
	var chains *chainIndex
	for i, row := range rows {
		if !ExpectsLedger(row) || pyTruthy(row["ledger_found"]) || pyTruthy(row["backfilled"]) {
			continue
		}
		denyTS, ok := anchorTS(rows, i)
		if !ok {
			continue
		}
		// A row reopened by reresolve or rejoin was resolved before this run, so the
		// Result's counts of waiting rows leave it out.
		waiting := !pyTruthy(row["_recheck"]) && row["_rejoin"] == nil

		if denyTS < ledgerRequiredTS {
			// A link from before the mandate is evidence the current rule never judges.
			if restoreLink(row) {
				continue
			}
			row["ledger_expected"] = false
			row["backfilled"] = true
			changed++
			r.say("  ts=%v deny=%d  pre-cutoff, no ledger required", row["ts"], int64(denyTS))
			continue
		}

		row["ledger_expected"] = true
		if chains == nil {
			chains = newChainIndex(rows)
		}
		var cand *LedgerMsg
		var join, why string
		if unharvested(row) {
			join, why = joinFor(row, denyTS), MissNoReader
		} else {
			cand, join, why = r.pickLedger(chains, i, denyTS, ledgers)
		}
		if cand == nil {
			if r.now() < denyTS+r.spanFor(join) {
				if popRecheck(row) {
					row["backfilled"] = true
				}
				restoreLink(row)
				r.say("  ts=%v deny=%d  window still open, skipping", row["ts"], int64(denyTS))
				continue
			}
			// No ledger in reach is no evidence against a link: its transcript may be gone.
			if (why == MissNoLedger || why == MissNoReader) && restoreLink(row) {
				r.say("  ts=%v deny=%d  link kept: no ledger left to judge it by", row["ts"], int64(denyTS))
				continue
			}
			delete(row, "_rejoin")
			// A recheck that finds the same miss changes nothing; a new reason is a stamp.
			recheck := popRecheck(row)
			restamp := !recheck || pyStr(row["ledger_miss"]) != why
			row["ledger_found"] = false
			row["ledger_join"] = join
			row["ledger_miss"] = why
			row["backfilled"] = true
			if restamp {
				changed++
				switch {
				case !waiting:
				case why == MissNoReader:
					if noReader == nil {
						noReader = map[string]int{}
					}
					noReader[pyStr(row["harness"])]++
				default:
					missed++
				}
				r.say("  ts=%v deny=%d  EXPECTED a ledger (round %v), none found: %s", row["ts"], int64(denyTS), row["firing"], why)
			}
			continue
		}

		delete(row, "_recheck")
		delete(row, "ledger_miss")
		text := cand.Text
		firing, _ := pyInt(row["firing"])
		if join == "chain" {
			text = gate.LedgerSection(text, firing)
		}
		for k, v := range gate.ParseLedgerText(text) {
			row[k] = v
		}
		if join == "chain" {
			row["ledger_round"] = firing
		}
		row["ledger_found"] = true
		row["ledger_ts"] = int64(cand.When)
		row["ledger_join"] = join
		if cand.block != nil {
			row["ledger_block"] = *cand.block
		} else {
			delete(row, "ledger_block")
		}
		row["backfilled"] = true
		if cand.Key != "" && pyStr(row["session_id"]) == "" && pyStr(row["thread_id"]) == "" {
			row["session_id"] = cand.Key
			// The row's thread key changed, and with it the chains of every later row.
			chains = nil
		}
		if sameLink(row) {
			restoreLink(row)
			continue
		}
		delete(row, "_rejoin")
		changed++
		if waiting {
			read++
		}
		r.say("  ts=%v deny=%d  ledger at %d join=%s: %v/%v",
			row["ts"], int64(denyTS), int64(cand.When), join,
			row["self_reported_accepted"], row["self_reported_rejected"])
	}

	for _, row := range rows {
		delete(row, "_recheck")
		restoreLink(row)
	}
	r.say("\n%d rows to update", changed)
	if changed == 0 {
		return Result{}
	}
	if !apply {
		r.say("dry run -- pass --apply to write")
		return Result{Changed: changed, Read: read, Missed: missed, NoReader: noReader}
	}
	if err := r.writeRows(rows, seenLines); err != nil {
		r.say("write failed: %v", err)
		return Result{Changed: changed, Err: err}
	}
	return Result{Changed: changed, Read: read, Missed: missed, NoReader: noReader}
}

// beforeSwap runs between writing the replacement shard and renaming it over the live one.
var beforeSwap = func() {}

// writeRows rewrites the shard, backing it up first and carrying through any rows the
// hook appended under the snapshot. It holds the shard's lock throughout. An append that
// outlasted its wait for the lock goes in unlocked, so after the rename the bytes that
// reached the replaced file past the read are appended to the new one; Log checks for
// its row under this lock before writing it again.
func (r *resolver) writeRows(rows []resolverRow, seenLines int) error {
	release, err := gate.LockLog(r.cfg)
	if err != nil {
		return err
	}
	defer release()
	log := r.cfg.LogFile()
	old, err := os.Open(log)
	if err != nil {
		return err
	}
	defer old.Close()
	data, err := io.ReadAll(old)
	if err != nil {
		return err
	}
	// An unlocked append may be mid-write; its partial line is left for the carry, which
	// takes it only once it is whole.
	data = data[:snapshotEnd(data)]
	backup, linked, err := newBackup(log, int64(r.now()), data)
	if err != nil {
		return err
	}
	tail := splitLines(string(data))
	if seenLines < len(tail) {
		tail = tail[seenLines:]
	} else {
		tail = nil
	}
	var sb strings.Builder
	for _, row := range rows {
		line, err := json.Marshal(row)
		if err != nil {
			return err
		}
		sb.Write(line)
		sb.WriteByte('\n')
	}
	for _, x := range tail {
		if strings.TrimSpace(x) != "" {
			sb.WriteString(x)
			sb.WriteByte('\n')
		}
	}
	tmp := log + ".tmp"
	if err := os.WriteFile(tmp, []byte(sb.String()), 0o600); err != nil {
		return err
	}
	beforeSwap()
	releaseSwap, err := gate.LockSwap(r.cfg)
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, log); err != nil {
		releaseSwap()
		os.Remove(tmp)
		return err
	}
	carried, extra, err := carryGrowth(old, int64(len(data)), log)
	releaseSwap()
	if err != nil {
		kept := linked
		if !kept && len(extra) > 0 {
			kept = appendTo(backup, extra) == nil
		}
		// No pruning here: the epoch order could pick the backup that holds the rows.
		if kept {
			return fmt.Errorf("carry rows appended during the rewrite (they are in %s): %w", filepath.Base(backup), err)
		}
		return fmt.Errorf("carry rows appended during the rewrite: %w", err)
	}
	pruneBackups(log, backupKeep)
	appended := ""
	if n := len(tail) + carried; n > 0 {
		appended = fmt.Sprintf("; %d row(s) appended during the run", n)
	}
	r.say("written; backup at %s%s", filepath.Base(backup), appended)
	return nil
}

// carryGrowth appends to the file at log whatever old holds past read bytes, up to
// snapshotEnd. It returns how many lines it carried and the bytes it read, which a failed
// append leaves uncarried. old is the shard a rename just replaced. An unlocked append
// can still be landing, and a reader may see part of it; that writer finds its shard
// replaced and writes the row again, so a part carried here would stay as a torn line.
func carryGrowth(old *os.File, read int64, log string) (int, []byte, error) {
	info, err := old.Stat()
	if err != nil {
		return 0, nil, err
	}
	if info.Size() <= read {
		return 0, nil, nil
	}
	extra := make([]byte, info.Size()-read)
	if _, err := old.ReadAt(extra, read); err != nil {
		return 0, nil, err
	}
	extra = extra[:snapshotEnd(extra)]
	if len(bytes.TrimSpace(extra)) == 0 {
		return 0, nil, nil
	}
	if extra[len(extra)-1] != '\n' {
		extra = append(extra, '\n')
	}
	if err := appendTo(log, extra); err != nil {
		return 0, extra, err
	}
	n := 0
	for _, x := range splitLines(string(extra)) {
		if strings.TrimSpace(x) != "" {
			n++
		}
	}
	return n, extra, nil
}

// newBackup preserves the shard at log under the first free .bak.<epoch> name from ts
// on, never writing over an existing file, which may still be a shard's inode. A hard
// link is the shard itself, so it keeps whatever reaches that file after the read;
// where linking is unsupported, it writes a copy of data. linked reports which.
func newBackup(log string, ts int64, data []byte) (path string, linked bool, err error) {
	for ; ; ts++ {
		path = log + fmt.Sprintf(".bak.%d", ts)
		err = os.Link(log, path)
		if err == nil {
			return path, true, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return path, false, err
	}
}

// appendTo appends data to the existing file at path as whole lines.
func appendTo(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(jsonl.Separated(path, data))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// pruneBackups removes all but the newest keep backups of the shard, ordered by the
// epoch in their names. A name with no epoch is left alone.
func pruneBackups(log string, keep int) {
	matches, _ := filepath.Glob(log + ".bak.*")
	type backup struct {
		path string
		ts   int64
	}
	var backups []backup
	for _, path := range matches {
		ts, err := strconv.ParseInt(strings.TrimPrefix(path, log+".bak."), 10, 64)
		if err != nil {
			continue
		}
		backups = append(backups, backup{path, ts})
	}
	sort.Slice(backups, func(i, j int) bool { return backups[i].ts > backups[j].ts })
	for i := keep; i < len(backups); i++ {
		os.Remove(backups[i].path)
	}
}

// CountUnresolved counts local-shard rows that owe a ledger the resolver has not yet
// stamped: a retry or cap the resolver would still act on. Read-only — status reads it
// to report resolver debt without invoking the resolver.
func CountUnresolved(cfg gate.Config) int {
	n := 0
	for _, line := range splitLedgerLines(cfg.LogFile()) {
		row := DecodeRow(line)
		if row == nil {
			continue
		}
		if ExpectsLedger(row) && !pyTruthy(row["ledger_found"]) && !pyTruthy(row["backfilled"]) {
			n++
		}
	}
	return n
}

// --- helpers -----------------------------------------------------------------

func splitLedgerLines(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return splitLines(string(data))
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// DecodeRow reads one ledger line the way the resolver does: numbers stay
// json.Number, so a rewrite reproduces the original text rather than a float's
// rendering of it.
func DecodeRow(line string) map[string]any {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil
	}
	return m
}

func popRecheck(row resolverRow) bool {
	had := pyTruthy(row["_recheck"])
	delete(row, "_recheck")
	return had
}

// pyNum mirrors Python's numeric read: json.Number, float or int yields a value; every
// other type (including a missing key's nil) yields ok=false.
func pyNum(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func pyInt(v any) (int, bool) {
	f, ok := pyNum(v)
	return int(f), ok
}

func pyStr(v any) string {
	s, _ := v.(string)
	return s
}

// pyTruthy mirrors Python truthiness for the value types the ledger carries.
func pyTruthy(v any) bool {
	switch n := v.(type) {
	case nil:
		return false
	case bool:
		return n
	case string:
		return n != ""
	case json.Number:
		f, _ := n.Float64()
		return f != 0
	case float64:
		return n != 0
	case int:
		return n != 0
	case int64:
		return n != 0
	case []any:
		return len(n) > 0
	case map[string]any:
		return len(n) > 0
	}
	return v != nil
}
