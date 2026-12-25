package gate

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// The digests of the templates. review.md's digest is the instrument's prompt
// half, so a change there makes every row written afterwards a different instrument;
// deny.md, cap.md, nitpick.md and adjudication.md are read by the agent alone and
// move no instrument.
// These are golden values, not a checksum of convenience. Regenerate one only
// when the prompt change is the intended change.
var promptDigests = map[string]struct {
	text string
	want string
}{
	"review":     {reviewPrompt, "ac303c690fb2bd7c07133c258018a6d5ce53efe19e14faf62495a0e06c98afa4"},
	"deny":       {denyTemplate, "b41dc55b945961b7028d6c7761ed5606e1c41c8e61ae735a4bd389b45c5b332c"},
	"cap":        {capTemplate, "90607693ab181ab69f9450fb3728ec940b8c34dfe846dcddd5aed93b1dcb685f"},
	"nitpick":    {nitpickTemplate, "56047a3169d3fc337bbf9558bb18ff1cbaae8c3c6232573dc3452a13c336f602"},
	"round-note": {roundNote, "f40acabd50e95481f309c08ccacf4cac025835d79e8e265601170f7c4a4d34c3"},
	// The deny's last paragraph, by reviewer.final_review.
	"final-review-note":    {finalReviewNote, "a5268fdd169e79a85e2b16e2b2e0f8e250af06f41912b1f9e937f61d52ccf375"},
	"no-final-review-note": {noFinalReviewNote, "c856d3c5300efbe3f945e7d5c92dd20265c550ae731433b84b7a607e8f64cdb3"},
	"rerun-note":           {rerunNoteText, "27d14c6916336301abd551b90d82d5fc799e027ae7d95b0520ef501c0efa9f1b"},
	// The author-side policy the deny, cap and nitpick templates and a branch review share.
	"adjudication": {adjudicationPolicy, "f3cd54c55b510bdc33054c708c1c49f966f4f2c85be7fdc1901f2e74936e4bec"},
	// The branch review's instrument prompt half, as review.md is the commit review's.
	"branch-review": {branchPrompt, "3e8e90af6d2a21b80df338024eafd95ff131dbdfd04aabd021ba0d37cdc0f784"},
}

func TestPromptDigestsArePinned(t *testing.T) {
	for name, tc := range promptDigests {
		sum := sha256.Sum256([]byte(tc.text))
		if got := hex.EncodeToString(sum[:]); got != tc.want {
			t.Errorf("%s.md digest = %s, want %s", name, got, tc.want)
		}
	}
}

func TestInstrumentID(t *testing.T) {
	c := Defaults()
	if got, want := c.InstrumentID(), "claude-sonnet-5-6/3/ac303c69/go-findings-v6-shell"; got != want {
		t.Errorf("InstrumentID() = %q, want %q", got, want)
	}
}

// Every placeholder the templates carry must be filled, or a literal `{firing}`
// reaches the agent.
func TestNoPlaceholderSurvivesFill(t *testing.T) {
	prompt := BuildReviewPrompt("msg", "diff", "ctx", Addendum{}, nil)
	deny := BuildDeny(3, "reviews", 2, 4, rerunNoteText, "feat: a subject", "", "a reviewer", false)
	capped := BuildCap(3, "reviews", 5, 4, "feat: a subject", "", "a reviewer")
	nitpick := BuildNitpick(3, "reviews", 2, "feat: a subject", "", "a reviewer")
	for name, out := range map[string]string{"review": prompt, "deny": deny, "cap": capped, "nitpick": nitpick} {
		for _, placeholder := range []string{
			"{message}", "{diff}", "{context}", "{count}", "{review}",
			"{firing}", "{cap}", "{round_note}", "{rerun_note}", "{subject}",
			"{chain}", "{reviewer}", "{sections}", "{adjudication}", "{cap_note}",
		} {
			if strings.Contains(out, placeholder) {
				t.Errorf("%s output still carries %s", name, placeholder)
			}
		}
	}
}

// The subject keys one chain. Two chains in one repo differ by it and by nothing else
// a row carries, and same-repo chain pairs outnumber cross-repo ones in every session.
func TestCommitSubject(t *testing.T) {
	cases := []struct{ in, want, why string }{
		{"feat: a thing\n\nbody line\n", "feat: a thing", "the first real line, not the body"},
		{"\n\n  feat: padded  \n", "feat: padded", "leading blank lines and padding go"},
		{"# a comment\nfeat: real\n", "feat: real", "a git comment line is not the subject"},
		{"", "", "no message, no key — those chains keep the bound they had"},
		{"#only a comment\n", "", "a message of comments alone yields nothing"},
	}
	for _, tc := range cases {
		if got := CommitSubject(tc.in); got != tc.want {
			t.Errorf("CommitSubject(%q) = %q, want %q — %s", tc.in, got, tc.want, tc.why)
		}
	}
	// Truncation is by rune. A byte cut lands mid-rune on any subject with an em-dash,
	// and the row and the header would then disagree on the key.
	long := strings.Repeat("é", MaxSubjectChars+20)
	if got := []rune(CommitSubject(long)); len(got) != MaxSubjectChars {
		t.Errorf("truncated to %d runes, want %d", len(got), MaxSubjectChars)
	}
}

// The subject the row stores and the subject the agent is handed must be one string.
func TestSubjectReachesTheHeader(t *testing.T) {
	const subject = "fix(resolver): chain join — one ledger per chain"
	if !strings.Contains(BuildDeny(3, "r", 2, 4, "", subject, "", "a reviewer", false), "review sequence, "+subject+"**") {
		t.Error("the deny header must carry the subject verbatim")
	}
	if !strings.Contains(BuildCap(3, "r", 5, 4, subject, "", "a reviewer"), "review sequence, "+subject+"**") {
		t.Error("the terminal header must carry it too")
	}
	if !strings.Contains(BuildNitpick(3, "r", 1, subject, "", "a reviewer"), "review sequence, "+subject+"**") {
		t.Error("the nitpick header must carry it too")
	}
	if !strings.Contains(BuildDeny(3, "r", 2, 4, "", "", "", "a reviewer", false), "review sequence, "+NoSubject+"**") {
		t.Error("an unread commit message still renders a header, matching no row")
	}
}

func TestChainIDReachesTheHeader(t *testing.T) {
	const subject = "fix(resolver): chain join"
	for name, out := range map[string]string{
		"deny":    BuildDeny(3, "r", 2, 4, "", subject, "7f3a2b9c", "a reviewer", false),
		"cap":     BuildCap(3, "r", 5, 4, subject, "7f3a2b9c", "a reviewer"),
		"nitpick": BuildNitpick(3, "r", 1, subject, "7f3a2b9c", "a reviewer"),
	} {
		start := strings.Index(out, "**"+LedgerHeader+" — review sequence")
		if start < 0 {
			t.Fatalf("%s renders no chain header", name)
		}
		header := strings.SplitN(out[start:], "\n", 2)[0]
		if BlockChainID(header) != "7f3a2b9c" || BlockSubject(header) != subject {
			t.Errorf("%s header %q must read back as the ID and the subject", name, header)
		}
	}
	legacy := BuildDeny(3, "r", 2, 4, "", subject, "", "a reviewer", false)
	if !strings.Contains(legacy, "review sequence, "+subject+"**") {
		t.Error("a chain with no ID renders the header it had before")
	}
	if BlockChainID("**Commit gate fired — chain ledger, fix: #abc123 in the parser**") != "" {
		t.Error("a hash inside the subject is not a chain ID")
	}
}

// The deny promises a review after the limit only where reviewer.final_review is on.
func TestTheDenySaysWhetherAReviewFollowsTheLimit(t *testing.T) {
	for final, want := range map[bool]string{true: "That round gets one final review", false: "lands with no review"} {
		if deny := BuildDeny(3, "r", 1, 4, "", "s", "", "a reviewer", final); !strings.Contains(deny, want) {
			t.Errorf("final_review %v: the deny lacks %q", final, want)
		}
	}
}

func TestFiringOneHasNoRoundNote(t *testing.T) {
	if strings.Contains(BuildDeny(3, "r", 1, 4, "", "s", "", "a reviewer", false), "This is firing") {
		t.Error("firing 1 must not carry the round note")
	}
	if !strings.Contains(BuildDeny(3, "r", 2, 4, "", "s", "", "a reviewer", false), "This is firing 2 of at most 4") {
		t.Error("firing 2 must carry the round note")
	}
}

// The prompt's own example is the parser's input contract. If a future edit rewrites
// the example into a shape CountFindings does not match, the gate would ask for a
// format it cannot count.
func TestReviewPromptExampleParsesAsFindings(t *testing.T) {
	if got := CountFindings(reviewPrompt); got != 2 {
		t.Errorf("strict counter reads %d findings in the prompt's example block, want 2", got)
	}
	if !strings.Contains(reviewPrompt, "NO FINDINGS") {
		t.Error("prompt no longer names the clean reply")
	}
}

// The deny, cap and nitpick templates tell the agent who wrote the reviews, and that name
// comes from the reviewer that ran. A provider or model spelled into the template
// would name the wrong panel on every machine configured differently.
func TestTemplatesNameNoReviewer(t *testing.T) {
	for name, tmpl := range map[string]string{"deny": denyTemplate, "cap": capTemplate, "nitpick": nitpickTemplate, "review": reviewPrompt} {
		for _, word := range []string{"gemini", "agy", "codex", "claude", "anthropic"} {
			if strings.Contains(strings.ToLower(tmpl), word) {
				t.Errorf("%s.md names %q; the reviewer is a placeholder", name, word)
			}
		}
	}
}

func TestReviewerLabel(t *testing.T) {
	cases := []struct{ provider, model, want string }{
		{"agy", "gemini-3.7-flash-high", "gemini-3.7-flash-high, via `agy`"},
		{"codex", "codex-default", "via `codex`"},
		{"claude-code", "", "via `claude-code`"},
		{"", "anything", "the configured reviewer"},
	}
	for _, tc := range cases {
		c := Config{ReviewerProvider: tc.provider, ReviewerModel: tc.model}
		if got := c.ReviewerLabel(); got != tc.want {
			t.Errorf("ReviewerLabel(%q, %q) = %q, want %q", tc.provider, tc.model, got, tc.want)
		}
	}
}
