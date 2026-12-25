package gate

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/steer-sh/steer-cli/internal/atomicfile"
	"github.com/steer-sh/steer-cli/internal/steerbin"
)

// The values of the reviewer.final_say setting: who decides when the author and the
// reviewer disagree about a finding.
const (
	FinalSayAuthor   = "author"
	FinalSayReviewer = "reviewer"
)

// ValidFinalSay reports whether v is a value of reviewer.final_say.
func ValidFinalSay(v string) bool { return v == FinalSayAuthor || v == FinalSayReviewer }

// PhaseRuling is the row of a retry's rulings on the findings of earlier rounds, under
// FinalSayReviewer. No panel ran for it, so it opens no chain and closes no round.
const PhaseRuling = "ruling"

var (
	//go:embed prompts/deny-reviewer.md
	denyReviewerTemplate string
	//go:embed prompts/dispute.md
	disputePrompt string
	//go:embed prompts/fixed.md
	fixedPrompt string
)

const (
	// maxRequestChars bounds the user's prompts a ruling reads.
	maxRequestChars = 24_000
	// maxRulingRuns bounds the calls on refusals that run at a time. The one call on
	// unrefused findings runs beside them.
	maxRulingRuns = 4
	// MaxRefusalChars bounds the evidence of one refusal.
	MaxRefusalChars = 4_000
)

// ChainFinding is one finding a blocked commit must answer under FinalSayReviewer.
type ChainFinding struct {
	// ID names the finding for the whole chain: R<round>-<position in the round>.
	ID        string `json:"id"`
	Severity  string `json:"severity"`
	File      string `json:"file"`
	Claim     string `json:"claim"`
	FailsWhen string `json:"fails_when"`
	// Final marks a finding that stood after a refusal: only a fix answers it.
	Final bool `json:"final,omitempty"`
	// Rule is the reviewed rule the finding names, "" for none.
	Rule string `json:"rule,omitempty"`
}

// openFindingsLife is how long a blocked commit with findings to answer waits for its
// retry. A repair can take longer than Config.StaleAfter, and an expired chain would
// reopen its final findings. The ledger resolver looks as far back by default.
const openFindingsLife = 4 * time.Hour

// chainLife is how long the blocked round state awaits its retry. A round at the block
// limit keeps StaleAfter: its retry cannot block, and later work must not inherit that.
func (c Config) chainLife(state ChainState) time.Duration {
	if len(state.Findings) > 0 && state.Firing+state.Holds < c.MaxFirings {
		return max(c.StaleAfter, openFindingsLife)
	}
	return c.StaleAfter
}

// block renders the finding in the form a review states it, opened by its chain ID.
func (f ChainFinding) block() string {
	text := fmt.Sprintf("[%s] SEVERITY: %s\n    FILE: %s\n    CLAIM: %s\n    FAILS WHEN: %s",
		f.ID, f.Severity, f.File, f.Claim, f.FailsWhen)
	if f.Rule != "" {
		text += "\n    RULE: " + f.Rule
	}
	return text
}

func findingBlocks(findings []ChainFinding) string {
	blocks := make([]string, len(findings))
	for i, f := range findings {
		blocks[i] = f.block()
	}
	return strings.Join(blocks, "\n\n")
}

func findingIDs(findings []ChainFinding) []string {
	ids := make([]string, len(findings))
	for i, f := range findings {
		ids[i] = f.ID
	}
	return ids
}

// reviewerDecides reports whether this request's chain runs under FinalSayReviewer. A
// chain without an ID cannot name its findings to the refuse command.
func (e *Engine) reviewerDecides(req Request) bool {
	return e.cfg.FinalSay == FinalSayReviewer && req.chainID != ""
}

var findingIndexRe = regexp.MustCompile(`\[\d+\]`)

// numberFindings replaces each complete finding's index with its chain ID, and returns
// the reviews so marked and the findings a commit must answer. A NITPICK finding gets
// an ID and is not among them.
func numberFindings(reviews []string, firing int) ([]string, []ChainFinding) {
	var required []ChainFinding
	n := 0
	marked := make([]string, len(reviews))
	for i, review := range reviews {
		rules := map[string]string{}
		for _, m := range ruleFindingRe.FindAllStringSubmatch(review, -1) {
			rules[m[3]] = strings.TrimSpace(m[len(m)-1])
		}
		marked[i] = reviewFindingRe.ReplaceAllStringFunc(review, func(block string) string {
			n++
			m := reviewFindingRe.FindStringSubmatch(block)
			f := ChainFinding{ID: fmt.Sprintf("R%d-%d", firing, n), Severity: strings.ToUpper(m[1]),
				File: m[2], Claim: m[3], FailsWhen: m[4], Rule: rules[m[3]]}
			if f.Severity != "NITPICK" {
				required = append(required, f)
			}
			at := findingIndexRe.FindStringIndex(block)
			return block[:at[0]] + "[" + f.ID + "]" + block[at[1]:]
		})
	}
	return marked, required
}

// refusal is the author's one answer to a finding it will not fix.
type refusal struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
	TS     int64  `json:"ts"`
}

func (c Config) refusalDir(chainID string) string {
	return filepath.Join(c.StateDir, "refusals", slugOrDefault(chainID, 32))
}

// Refuse records the author's refusal of findings in the blocked chain chainID, and
// returns the IDs that still need an answer. It records nothing when any ID cannot be
// refused.
func Refuse(cfg Config, chainID string, ids []string, reason string) ([]string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, errors.New("a refusal needs its evidence: a file and line, a test name, or the user's words")
	}
	if len(reason) > MaxRefusalChars {
		return nil, fmt.Errorf("the evidence is %d bytes; the limit is %d", len(reason), MaxRefusalChars)
	}
	state, ok := blockedChain(cfg, chainID)
	if !ok {
		return nil, fmt.Errorf("no blocked commit on this machine has review sequence %q with findings to answer", chainID)
	}
	open := map[string]ChainFinding{}
	for _, f := range state.Findings {
		open[f.ID] = f
	}
	for i, id := range ids {
		ids[i] = strings.ToUpper(strings.TrimSpace(id))
		f, ok := open[ids[i]]
		if !ok {
			return nil, fmt.Errorf("%q is not a finding this commit must answer; those are %s",
				ids[i], strings.Join(findingIDs(state.Findings), ", "))
		}
		if f.Final {
			return nil, fmt.Errorf("%s is final: a reviewer already ruled on its refusal, so it must be fixed", f.ID)
		}
	}
	dir := cfg.refusalDir(chainID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	for _, id := range ids {
		raw, err := json.Marshal(refusal{ID: id, Reason: reason, TS: time.Now().Unix()})
		if err != nil {
			return nil, err
		}
		if err := atomicfile.WriteFile(filepath.Join(dir, id+".json"), append(raw, '\n'), 0o600); err != nil {
			return nil, err
		}
	}
	refused := loadRefusals(cfg, chainID)
	var left []string
	for _, f := range state.Findings {
		if _, ok := refused[f.ID]; !ok {
			left = append(left, f.ID)
		}
	}
	return left, nil
}

// blockedChain finds the chain state chainID names among the states awaiting a retry.
func blockedChain(cfg Config, chainID string) (ChainState, bool) {
	paths, _ := filepath.Glob(filepath.Join(cfg.StateDir, "*.json"))
	for _, path := range paths {
		if strings.HasPrefix(filepath.Base(path), "cleared-") {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var state ChainState
		if json.Unmarshal(raw, &state) == nil && state.ChainID == chainID && chainID != "" &&
			state.AwaitingRetry && len(state.Findings) > 0 &&
			time.Since(time.Unix(state.TS, 0)) < cfg.chainLife(state) {
			return state, true
		}
	}
	return ChainState{}, false
}

// loadRefusals returns the chain's recorded refusals by finding ID.
func loadRefusals(cfg Config, chainID string) map[string]string {
	out := map[string]string{}
	paths, _ := filepath.Glob(filepath.Join(cfg.refusalDir(chainID), "*.json"))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var r refusal
		if json.Unmarshal(raw, &r) == nil && r.ID != "" && r.Reason != "" {
			out[r.ID] = r.Reason
		}
	}
	return out
}

// clearRefusals drops the chain's refusals, and those of chains past openFindingsLife.
func (e *Engine) clearRefusals(chainID string) {
	os.RemoveAll(e.cfg.refusalDir(chainID))
	root := filepath.Join(e.cfg.StateDir, "refusals")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) >= openFindingsLife {
			os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
}

// The verdicts of a ruling. VerdictNone is a reviewer that gave no decision; its
// finding stops blocking, because a gate that cannot answer fails open.
const (
	VerdictStands    = "stands"
	VerdictWithdrawn = "withdrawn"
	VerdictFixed     = "fixed"
	VerdictNone      = "none"
	// VerdictUnruled is a finding a reviewer that answered did not rule on, or a refusal
	// no reviewer was started on in time. It stays open and can be refused again.
	VerdictUnruled = "unruled"
)

// ruled is one finding's verdict.
type ruled struct {
	ChainFinding
	Verdict string
	// Refusal is the author's evidence, "" for a finding the author did not refuse.
	Refusal string
	// Reason is the reviewer's account of a ruling on a refusal.
	Reason string
}

// rulings is the outcome of one retry's rulings.
type rulings struct {
	ruled []ruled
	runs  []ReviewRun
	// open are the findings that still block, a refused one now final.
	open []ChainFinding
}

func (r rulings) count(verdict string) int {
	n := 0
	for _, f := range r.ruled {
		if f.Verdict == verdict {
			n++
		}
	}
	return n
}

func (r rulings) withVerdict(verdict string) []ChainFinding {
	var out []ChainFinding
	for _, f := range r.ruled {
		if f.Verdict == verdict {
			out = append(out, f.ChainFinding)
		}
	}
	return out
}

// row is the ledger row of the rulings.
func (r rulings) row(session string, firing, blocks int, blocked bool) Row {
	entries := make([]Row, 0, len(r.ruled))
	for _, f := range r.ruled {
		entry := Row{"id": f.ID, "severity": f.Severity, "file": f.File, "claim": f.Claim,
			"verdict": f.Verdict, "refused": f.Refusal != ""}
		if f.Refusal != "" {
			entry["refusal"], entry["reason"] = f.Refusal, f.Reason
		}
		entries = append(entries, entry)
	}
	return Row{"ts": time.Now().Unix(), "phase": PhaseRuling, "firing": firing, "blocks": blocks,
		"blocked": blocked, "rulings": entries, "ruling_runs": runEntries(r.runs),
		"findings_open": findingIDs(r.open), "session_id": session}
}

// rule decides the state's findings against the diff p. A refused finding gets a call of
// its own, shared by the findings one refusal answers together. An unrefused finding
// stands on an unchanged diff without a call; on a changed one a single call says which
// of them are fixed. The calls share one ReviewTimeout, which a panel running beside
// them has too.
func (e *Engine) rule(ctx context.Context, req Request, state ChainState, p prepared, changed bool) rulings {
	ctx, cancel := context.WithTimeout(ctx, e.cfg.ReviewTimeout)
	defer cancel()
	refused := loadRefusals(e.cfg, state.ChainID)
	out := rulings{ruled: make([]ruled, len(state.Findings))}

	groups := map[string][]int{}
	var claimed []int
	for i, f := range state.Findings {
		out.ruled[i] = ruled{ChainFinding: f, Verdict: VerdictStands}
		reason, ok := refused[f.ID]
		switch {
		case ok && !f.Final:
			out.ruled[i].Refusal = reason
			groups[reason] = append(groups[reason], i)
		case changed:
			claimed = append(claimed, i)
		}
	}
	reasons := make([]string, 0, len(groups))
	for reason := range groups {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)

	members := func(at []int) []ChainFinding {
		findings := make([]ChainFinding, len(at))
		for n, i := range at {
			findings[n] = state.Findings[i]
		}
		return findings
	}
	request := e.requestBlock(req)
	ask := e.panel.asker(req.Repo, req.Spec)
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, maxRulingRuns)
	begun := time.Now()
	// late runs in place of a call that a slot reached with under half the timeout left.
	run := func(tmpl string, fields map[string]string, settle func(reply string), late func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if late != nil {
				slots <- struct{}{}
				defer func() { <-slots }()
				if time.Since(begun) > e.cfg.ReviewTimeout/2 {
					mu.Lock()
					defer mu.Unlock()
					late()
					return
				}
			}
			start := time.Now()
			result := classifyRuling(ask(ctx, e.fitRuling(req, p, tmpl, fields)))
			result.Elapsed = time.Since(start)
			mu.Lock()
			defer mu.Unlock()
			out.runs = append(out.runs, result)
			settle(result.Text)
		}()
	}
	for _, reason := range reasons {
		at := groups[reason]
		findings := members(at)
		run(disputePrompt, map[string]string{"request": request, "ending": disputeEnding(findings),
			"finding": NeutralizeTags(findingBlocks(findings)), "refusal": NeutralizeTags(reason),
		}, func(reply string) {
			verdicts := idVerdicts(reply)
			missing := VerdictNone
			if len(at) == 1 {
				missing = disputeVerdict(reply)
			} else if reply != "" {
				missing = VerdictUnruled
			}
			for _, i := range at {
				verdict := verdicts[state.Findings[i].ID]
				if verdict != VerdictStands && verdict != VerdictWithdrawn {
					verdict = missing
				}
				out.ruled[i].Verdict = verdict
				out.ruled[i].Reason = truncateRunes(reply, maxReasonChars)
			}
		}, func() {
			for _, i := range at {
				out.ruled[i].Verdict = VerdictUnruled
			}
		})
	}
	if len(claimed) > 0 {
		findings := members(claimed)
		run(fixedPrompt, map[string]string{"request": request,
			"finding": NeutralizeTags(findingBlocks(findings)), "example": findings[0].ID,
		}, func(reply string) {
			verdicts := idVerdicts(reply)
			for _, i := range claimed {
				out.ruled[i].Verdict = VerdictUnruled
				if reply == "" {
					out.ruled[i].Verdict = VerdictNone
				}
				if v := verdicts[state.Findings[i].ID]; v == VerdictStands || v == VerdictFixed {
					out.ruled[i].Verdict = v
				}
			}
		}, nil)
	}
	wg.Wait()
	for _, f := range out.ruled {
		if f.Verdict == VerdictStands || f.Verdict == VerdictUnruled {
			f.Final = f.Final || (f.Refusal != "" && f.Verdict == VerdictStands)
			out.open = append(out.open, f.ChainFinding)
		}
	}
	return out
}

// maxReasonChars bounds the reviewer's account of one ruling.
const maxReasonChars = 1_500

var (
	// A decision line may go on after "stands" alone. Any text after "withdrawn" or "fixed"
	// can qualify it, so that line gives no decision.
	decisionRe   = regexp.MustCompile("(?im)^[ \\t*_`]*DECISION:[ \\t*_`\"']*(?:(stands)([^a-z0-9\\r\\n][^\\r\\n]*)?|(withdrawn)[ \\t*_`\"'.]*)\\r?$")
	idDecisionRe = regexp.MustCompile("(?im)^[ \\t*_`\\[-]*(R\\d+-\\d+)[\\]*_`]*:[ \\t*_`]*DECISION:[ \\t*_`\"']*(?:(stands)([^a-z0-9\\r\\n][^\\r\\n]*)?|(fixed|withdrawn)[ \\t*_`\"'.]*)\\r?$")
)

// disputeEnding asks for one decision, or for one per ID when a single refusal answers
// several findings: one of them can stand while another is false.
func disputeEnding(findings []ChainFinding) string {
	if len(findings) == 1 {
		return "Then end with exactly one line: DECISION: stands, or DECISION: withdrawn."
	}
	lines := make([]string, len(findings))
	for i, f := range findings {
		lines[i] = f.ID + ": DECISION: <stands or withdrawn>"
	}
	return "The refusal answers several findings. Rule on each one alone. Then end with exactly one line for " +
		"each finding ID, in this form:\n" + strings.Join(lines, "\n")
}

// disputeVerdict reads a dispute reply's last decision line.
func disputeVerdict(reply string) string {
	all := decisionRe.FindAllStringSubmatch(reply, -1)
	if len(all) == 0 {
		return VerdictNone
	}
	last := all[len(all)-1]
	return strings.ToLower(last[1] + last[3])
}

// idVerdicts reads a reply's decision for each finding ID.
func idVerdicts(reply string) map[string]string {
	out := map[string]string{}
	for _, m := range idDecisionRe.FindAllStringSubmatch(reply, -1) {
		out[strings.ToUpper(m[1])] = strings.ToLower(m[2] + m[4])
	}
	return out
}

// classifyRuling is Classify for a reply that answers with decision lines.
func classifyRuling(raw RawRun) ReviewRun {
	run := ReviewRun{Outcome: raw.Outcome, Detail: raw.Detail, ResponseModel: raw.ResponseModel,
		Usage: raw.Usage, Tools: raw.Tools}
	if raw.Outcome != "" {
		return run
	}
	text := strings.TrimSpace(raw.Response)
	switch {
	case text == "":
		run.Outcome, run.Detail = OutcomeEmpty, strings.TrimSpace(raw.Error)
	case disputeVerdict(text) == VerdictNone && len(idVerdicts(text)) == 0:
		run.Outcome, run.Detail = OutcomeLost, text
	default:
		run.Outcome, run.Text = OutcomeOK, text
	}
	return run
}

// fitRuling renders a ruling prompt, with the diff rendered again under a smaller
// budget while the prompt is over the reviewer's byte limit.
func (e *Engine) fitRuling(req Request, p prepared, tmpl string, fields map[string]string) string {
	notes := e.unstagedNote(req, p) + req.addendum.ruleTexts(p.rulePaths)
	build := func(diff string) string {
		all := map[string]string{"message": NeutralizeTags(req.Message), "diff": NeutralizeTags(diff), "notes": notes}
		for key, value := range fields {
			all[key] = value
		}
		return fillPrompt(tmpl, all)
	}
	prompt := build(p.diff)
	if e.promptLimit <= 0 {
		return prompt
	}
	fitBudget(len(prompt), e.promptLimit, min(e.cfg.MaxDiffChars, len(p.diff)), func(budget int) (int, bool) {
		diff, ok := e.rerender(req, p, budget)
		if !ok {
			return 0, false
		}
		prompt = build(diff)
		return len(prompt), true
	})
	return prompt
}

// requestBlock renders the user's prompts of the session for a ruling, newest kept
// first within maxRequestChars, or "" when the adapter saved none.
func (e *Engine) requestBlock(req Request) string {
	name, _ := req.RowExtra["task_file"].(string)
	if name == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(e.cfg.TaskDir(), filepath.Base(name)))
	if err != nil {
		return ""
	}
	var turns []string
	for _, line := range strings.Split(string(raw), "\n") {
		var turn Turn
		if json.Unmarshal([]byte(line), &turn) == nil && strings.TrimSpace(turn.Text) != "" {
			turns = append(turns, strings.TrimSpace(turn.Text))
		}
	}
	var kept []string
	left := maxRequestChars
	for i := len(turns) - 1; i >= 0 && left > 0; i-- {
		text := truncateRunes(turns[i], left)
		left -= len(text)
		kept = append([]string{text}, kept...)
	}
	if len(kept) == 0 {
		return ""
	}
	note := ""
	if len(kept) < len(turns) {
		note = fmt.Sprintf(" The %d earlier ones are left out.", len(turns)-len(kept))
	}
	return "The user's requests to the author in this session, oldest first." + note + "\n<user-request>\n" +
		NeutralizeTags(strings.Join(kept, "\n\n")) + "\n</user-request>\n\n"
}

// settledBlock tells a panel which earlier findings are not its to raise: those a
// reviewer withdrew, those whose refusal is being ruled on beside this review, and the
// final ones, which a repeat under a new ID would open to a second refusal.
func settledBlock(findings []ChainFinding) string {
	if len(findings) == 0 {
		return ""
	}
	return "\n\nThe gate rules on the findings below separately. Do not report one of them again. A new " +
		"defect in the same code is still a finding.\n<settled-findings>\n" +
		NeutralizeTags(findingBlocks(findings)) + "\n</settled-findings>"
}

// retryUnderReviewer answers the retry of a round whose findings the reviewer decides.
// closeRound writes the round's retry row and clears the chain state.
func (e *Engine) retryUnderReviewer(ctx context.Context, req Request, chain *Chain, state ChainState,
	after DiffResult, changed bool, notice string, firing int, closeRound func() error) Decision {
	blocks := firing + state.Holds
	atCap := blocks >= e.cfg.MaxFirings
	if changed || state.Unread {
		return e.reviewUnderReviewer(ctx, req, chain, state, after, changed, notice, firing, atCap, closeRound)
	}

	p := prepared{diff: after.Text, raw: after.Raw}
	if paths, ok := ChangedFiles(e.cfg, req.Repo, req.Spec); ok {
		p.paths, p.rulePaths = paths, paths
		if split, ok := RuleMatchFiles(e.cfg, req.Repo, req.Spec); ok {
			p.rulePaths = split
		}
	}
	r := e.rule(ctx, req, state, p, false)
	e.clearRefusals(state.ChainID)
	blocked := len(r.open) > 0 && !atCap
	rowBlocks := blocks
	if blocked {
		rowBlocks++
	}
	err := e.log(req, r.row(req.SessionID, firing, rowBlocks, blocked))
	if blocked {
		state.Findings, state.Holds, state.TS = r.open, state.Holds+1, time.Now().Unix()
		state.Withdrawn = append(state.Withdrawn, r.withVerdict(VerdictWithdrawn)...)
		if serr := chain.Save(state); serr != nil && err == nil {
			err = serr
		}
		return Decision{Kind: Deny, LedgerError: err,
			Reason: buildHold(r, state.ChainID, req.RerunNote, blocks+1, e.cfg.MaxFirings) + separated(notice),
			SystemMessage: fmt.Sprintf("[commit-gate] Commit blocked — %s. Block %d of at most %d.",
				r.summary(), blocks+1, e.cfg.MaxFirings)}
	}

	if cerr := closeRound(); cerr != nil && err == nil {
		err = cerr
	}
	e.clearLive(req)
	ending := ClearedWithdrawn
	if r.count(VerdictNone) > 0 {
		ending = ClearedUnruled
	}
	text := fmt.Sprintf("the review sequence ended after %d block(s) — %s. The gate does not block it.", blocks, r.summary())
	if len(r.open) > 0 {
		ending = ClearedCap
		text = fmt.Sprintf("the review sequence reached its limit of %s — %s. The gate does not block it.%s",
			BlockingRounds(e.cfg.MaxFirings), r.summary(), openNote(r.open))
	}
	if notice == "" {
		if cerr := chain.RememberCleared(after.Raw, req.Channel, ending); cerr != nil && err == nil {
			err = cerr
		}
	}
	return e.release(proceed(ContextOnly, req, after.Raw, firing, text+separated(notice), err), req, firing, 0)
}

// reviewUnderReviewer reviews a changed retry with a panel, and rules on the earlier
// findings beside it.
func (e *Engine) reviewUnderReviewer(ctx context.Context, req Request, chain *Chain, state ChainState,
	after DiffResult, changed bool, notice string, firing int, atCap bool, closeRound func() error) Decision {
	next := firing + 1
	p, status, logErr := e.prepare(req, next, &after)
	req.rulePaths = p.rulePaths
	p.notice = notice
	if status != "" {
		// Nothing was reviewed, so the round still awaits its answer.
		if notice != "" && status == "empty" {
			return proceed(ContextOnly, req, state.Diff, firing, notice, logErr)
		}
		d := e.skipped(req, status, logErr)
		if d.Kind != Silent {
			note := fmt.Sprintf(" The blocked change still has %d finding(s) to fix or refuse.", len(state.Findings))
			d.Receipt = false
			d.Reason += note
			d.SystemMessage += note
		}
		return d
	}
	e.clearLive(req)
	if err := closeRound(); err != nil && logErr == nil {
		logErr = err
	}
	// The round stays on disk until this review ends, so an interrupted retry forgets no
	// finding.
	state.Closed = true
	if err := chain.Save(state); err != nil && logErr == nil {
		logErr = err
	}

	refused := loadRefusals(e.cfg, state.ChainID)
	settled := append([]ChainFinding(nil), state.Withdrawn...)
	for _, f := range state.Findings {
		if _, ok := refused[f.ID]; ok || f.Final {
			settled = append(settled, f)
		}
	}
	req.settled = settledBlock(settled)
	done := make(chan rulings, 1)
	go func(req Request) { done <- e.rule(ctx, req, state, p, changed) }(req)
	earlier := &earlierRound{withdrawn: state.Withdrawn}
	earlier.wait = sync.OnceValue(func() rulings {
		r := <-done
		e.clearRefusals(state.ChainID)
		return r
	})
	req.earlier = earlier

	var d Decision
	terminal := 0
	if atCap {
		d, terminal = e.terminalReview(ctx, req, chain, p, "", next, !state.Unread && after.Raw == state.Diff)
		r := earlier.wait()
		if len(r.open) > 0 {
			d.Reason += openNote(r.open)
			d.SystemMessage += openNote(r.open)
		}
	} else {
		d, terminal = e.reviewCommit(ctx, req, chain, p, next)
	}
	blocks := firing + state.Holds
	if d.Kind == Deny {
		blocks++
	} else if err := chain.Clear(); err != nil && logErr == nil {
		logErr = err
	}
	if summary := earlier.wait().summary(); d.Kind != Deny && summary != "" {
		d.Reason += "\n\nOn earlier rounds: " + summary + "."
		d.SystemMessage += " On earlier rounds: " + summary + "."
	}
	if err := e.log(req, earlier.wait().row(req.SessionID, next, blocks, d.Kind == Deny)); err != nil && logErr == nil {
		logErr = err
	}
	return e.release(withLedgerError(d, logErr), req, firing, terminal)
}

// earlierRound carries what a review needs of its chain under FinalSayReviewer.
type earlierRound struct {
	withdrawn []ChainFinding
	// wait returns the rulings on the earlier rounds' findings.
	wait func() rulings
}

// earlierRulings waits for the rulings beside this review; none on a first round.
func (r Request) earlierRulings() rulings {
	if r.earlier == nil {
		return rulings{}
	}
	return r.earlier.wait()
}

// summary says what the rulings decided, for the operator.
func (r rulings) summary() string {
	var parts []string
	refused, upheld := 0, 0
	for _, f := range r.ruled {
		if f.Refusal != "" {
			refused++
			if f.Verdict == VerdictStands {
				upheld++
			}
		}
	}
	if refused == 0 && len(r.runs) == 0 && len(r.open) > 0 {
		parts = append(parts, "the diff did not change and the agent refused nothing")
	}
	if n := r.count(VerdictWithdrawn); n > 0 {
		parts = append(parts, fmt.Sprintf("the reviewer withdrew %d finding(s) the agent refused", n))
	}
	if n := r.count(VerdictFixed); n > 0 {
		parts = append(parts, fmt.Sprintf("the reviewer found %d finding(s) fixed", n))
	}
	if upheld > 0 {
		parts = append(parts, fmt.Sprintf("the reviewer upheld %d finding(s) the agent refused", upheld))
	}
	if n := r.count(VerdictNone); n > 0 {
		parts = append(parts, fmt.Sprintf("the reviewer gave no ruling on %d finding(s), which no longer block (%s)",
			n, ReviewerTrouble(r.runs)))
	}
	if n := r.count(VerdictUnruled); n > 0 {
		parts = append(parts, fmt.Sprintf("%d finding(s) got no ruling and stay open", n))
	}
	if len(r.open) > 0 {
		parts = append(parts, fmt.Sprintf("%d finding(s) still need a fix", len(r.open)))
	}
	return strings.Join(parts, "; ")
}

// openNote lists the findings a commit lands with, for the agent and the operator.
func openNote(open []ChainFinding) string {
	if len(open) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n\nThe commit lands with %d finding(s) still open:", len(open))
	for _, f := range open {
		fmt.Fprintf(&b, "\n- %s, %s: %s", f.Severity, f.File, truncateRunes(f.Claim, maxLiveClaimChars))
	}
	return b.String()
}

// rulingText tells the agent how each refusal was ruled.
func (r rulings) rulingText() string {
	var b strings.Builder
	var accounts []string
	for _, f := range r.ruled {
		if f.Refusal == "" {
			continue
		}
		switch f.Verdict {
		case VerdictStands:
			fmt.Fprintf(&b, "%s STANDS and is now FINAL.\n", f.ID)
			if f.Reason != "" && !slices.Contains(accounts, f.Reason) {
				accounts = append(accounts, f.Reason)
			}
		case VerdictUnruled:
			fmt.Fprintf(&b, "%s got no ruling and stays open. Refuse it again or fix it.\n", f.ID)
		case VerdictWithdrawn:
			fmt.Fprintf(&b, "%s is WITHDRAWN. It needs no change.\n", f.ID)
		default:
			fmt.Fprintf(&b, "%s got no ruling and no longer blocks.\n", f.ID)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	for _, account := range accounts {
		b.WriteString("The reviewer's reason: " + account + "\n")
	}
	return b.String() + "\n"
}

// openText lists the findings of earlier rounds that still block.
func (r rulings) openText() string {
	if len(r.open) == 0 {
		return ""
	}
	blocks := make([]string, len(r.open))
	for i, f := range r.open {
		blocks[i] = f.block()
		if f.Final {
			blocks[i] += "\n    FINAL: fix it; it cannot be refused again."
		}
	}
	return "--- STILL OPEN FROM EARLIER ROUNDS ---\n" + strings.Join(blocks, "\n\n") + "\n--- END STILL OPEN ---\n\n"
}

// refuseCommand is the start of the command that refuses a finding of this chain.
func refuseCommand(chainID string) string { return steerbin.Command("commit-gate refuse " + chainID) }

// buildHold is the deny of a retry whose diff did not change while findings stay open.
func buildHold(r rulings, chainID, rerun string, block, limit int) string {
	text := "[commit-gate] BLOCKED: this diff is the one the reviewers already read, and it still has findings that " +
		"block it. No new review ran.\n\n" + r.rulingText() + r.openText() +
		"Fix each finding above and stage the fix."
	for _, f := range r.open {
		if !f.Final {
			text += " Or refuse one that is not FINAL, with evidence, as its own command before the commit:\n\n   " +
				refuseCommand(chainID) + " " + f.ID + " \"the evidence\"\n\n"
			break
		}
	}
	return strings.TrimRight(text, "\n ") + "\n\n" + rerun + fmt.Sprintf("Then retry the commit. This is block %d of at most %d. "+
		"The ledger is still due once the commit succeeds.", block, limit)
}

// buildDenyReviewer renders the deny of a reviewed round under FinalSayReviewer.
func buildDenyReviewer(count int, review string, r rulings, required []ChainFinding, firing, block, limit int,
	rerun, subject, chainID, reviewer string, finalReview bool) string {
	round := ""
	if firing != 1 {
		round = fmt.Sprintf("This is review round %d, and block %d of at most %d. The reviewers below read "+
			"the current diff.\n\n", firing, block, limit)
	}
	if subject == "" {
		subject = NoSubject
	}
	retry := "A retry with an unchanged diff and an unanswered finding is blocked without a review."
	if block >= limit {
		retry = ""
	}
	if count == 0 {
		review = "No reviewer answered, so this diff is UNREVIEWED. The findings of earlier rounds block it."
		retry = "The next retry is reviewed, changed or not."
		if block >= limit && !finalReview {
			retry = "The next retry lands with no review."
		}
	} else if review == "" {
		review = "NO FINDINGS"
	}
	id := "FINDING_ID"
	for _, f := range append(append([]ChainFinding(nil), required...), r.open...) {
		if !f.Final {
			id = f.ID
			break
		}
	}
	return fill(denyReviewerTemplate, map[string]string{
		"count": fmt.Sprint(count), "review": review, "cap": fmt.Sprint(limit), "firing": fmt.Sprint(firing),
		"round_note": round, "rerun_note": rerun, "subject": subject, "chain": chainSlot(chainID),
		"reviewer": reviewer, "carried": r.rulingText() + r.openText(), "refuse": refuseCommand(chainID), "id": id, "retry": retry,
	})
}
