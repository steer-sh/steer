package gate

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"strings"
)

// The prompts. Their digests are pinned: the instrument digest is a hash of
// reviewPrompt, so a drift there silently reclassifies every row that follows.
var (
	//go:embed prompts/review.md
	reviewPrompt string
	//go:embed prompts/deny.md
	denyTemplate string
	//go:embed prompts/cap.md
	capTemplate string
	//go:embed prompts/nitpick.md
	nitpickTemplate string
	//go:embed prompts/round-note.md
	roundNote string
	//go:embed prompts/final-review-note.md
	finalReviewNote string
	//go:embed prompts/no-final-review-note.md
	noFinalReviewNote string
	//go:embed prompts/rerun-note.md
	rerunNoteText string
	//go:embed prompts/adjudication.md
	adjudicationPolicy string
)

// AdjudicationPolicy is the policy an author applies to each review finding before
// it edits: the deny, cap and nitpick templates carry it, and a branch review hands
// it to the agent that rules.
func AdjudicationPolicy() string {
	return strings.TrimRight(adjudicationPolicy, "\n")
}

// indentedPolicy is AdjudicationPolicy with each non-empty line indented three
// spaces, for a template that places it inside a numbered item.
func indentedPolicy() string {
	lines := strings.Split(AdjudicationPolicy(), "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = "   " + line
		}
	}
	return strings.Join(lines, "\n")
}

// MaxSubjectChars bounds the chain key. The template hands the agent the same
// truncation the row stores, so the two carry one string and match exactly.
const MaxSubjectChars = 100

// NoSubject stands in when the commit message could not be read. It never matches a
// row, which leaves those chains on the bound they were joined by before.
const NoSubject = "this commit"

// CommitSubject is the commit message's first real line, truncated to whole runes.
func CommitSubject(message string) string {
	for _, line := range strings.Split(message, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if runes := []rune(line); len(runes) > MaxSubjectChars {
			line = strings.TrimSpace(string(runes[:MaxSubjectChars]))
		}
		return line
	}
	return ""
}

func fill(tmpl string, fields map[string]string) string {
	pairs := make([]string, 0, len(fields)*2)
	for key, value := range fields {
		pairs = append(pairs, "{"+key+"}", value)
	}
	return strings.NewReplacer(pairs...).Replace(tmpl)
}

// fillPrompt is fill for a prompt a reviewer reads, with U+FFFD in place of bytes that
// are not UTF-8: Codex refuses a prompt that holds one. The replacement can lengthen
// the text, so a byte limit is measured on the result.
func fillPrompt(tmpl string, fields map[string]string) string {
	return strings.ToValidUTF8(fill(tmpl, fields), "\uFFFD")
}

// BuildReviewPrompt assembles the reviewer prompt. `context` is already a rendered
// block (or empty); message and diff must be neutralised by the caller. The
// addendum's block and the reviewed rules that paths match follow the context in the
// same slot, so the stock template and its digest are unchanged.
func BuildReviewPrompt(message, diff, context string, addendum Addendum, paths []string) string {
	return fillPrompt(reviewPrompt, map[string]string{
		"message": message, "diff": diff,
		"context": context + addendum.Block() + addendum.RulesBlock(paths),
	})
}

// chainSlot renders a chain ID into the header, or nothing for a chain started before
// IDs existed.
func chainSlot(chainID string) string {
	if chainID == "" {
		return ""
	}
	return " #" + chainID
}

// BuildDeny renders the blocking message the agent reads on a fired gate.
func BuildDeny(count int, review string, firing, cap int, rerun, subject, chainID, reviewer string, finalReview bool) string {
	capNote := noFinalReviewNote
	if finalReview {
		capNote = finalReviewNote
	}
	round := ""
	if firing != 1 {
		round = fill(roundNote, map[string]string{
			"firing": fmt.Sprint(firing), "cap": fmt.Sprint(cap),
		})
	}
	if subject == "" {
		subject = NoSubject
	}
	return fill(denyTemplate, map[string]string{
		"count": fmt.Sprint(count), "review": review, "cap": fmt.Sprint(cap),
		"firing": fmt.Sprint(firing), "round_note": round, "rerun_note": rerun,
		"subject": subject, "chain": chainSlot(chainID), "reviewer": reviewer,
		"adjudication": AdjudicationPolicy(),
		"cap_note":     fill(strings.TrimRight(capNote, "\n"), map[string]string{"cap": fmt.Sprint(cap)}),
	})
}

// BuildCap renders the capped chain's terminal, non-blocking review message.
func BuildCap(count int, review string, firing, cap int, subject, chainID, reviewer string) string {
	if subject == "" {
		subject = NoSubject
	}
	return fill(capTemplate, map[string]string{
		"count": fmt.Sprint(count), "review": review,
		"firing": fmt.Sprint(firing), "cap": fmt.Sprint(cap), "last": fmt.Sprint(firing - 1),
		"subject": subject, "chain": chainSlot(chainID), "reviewer": reviewer,
		"adjudication": indentedPolicy(),
	})
}

// BuildNitpick renders the non-blocking message for a round whose findings were all
// rated NITPICK. firing is that round, which the ledger answers as terminal after one
// section for each earlier round, all of which blocked.
func BuildNitpick(count int, review string, firing int, subject, chainID, reviewer string) string {
	if subject == "" {
		subject = NoSubject
	}
	sections := make([]string, 0, firing)
	for r := 1; r < firing; r++ {
		sections = append(sections, fmt.Sprintf("**Round %d, blocking**", r))
	}
	sections = append(sections, fmt.Sprintf("**Round %d, terminal**", firing))
	return fill(nitpickTemplate, map[string]string{
		"count": fmt.Sprint(count), "review": review, "firing": fmt.Sprint(firing),
		"sections": strings.Join(sections, ", "), "subject": subject,
		"chain": chainSlot(chainID), "reviewer": reviewer,
		"adjudication": indentedPolicy(),
	})
}

// RerunNoteText is prepended to the deny only when the denied command writes a file or
// stages before its commit. A deny stops the whole command, so neither step ran. The
// shell-command adapters decide through cc.RerunNote and pass the result to BuildDeny.
func RerunNoteText() string { return rerunNoteText }

// PromptDigest is the first 8 hex chars of sha256(reviewPrompt) — the instrument's
// prompt half.
func PromptDigest() string {
	sum := sha256.Sum256([]byte(reviewPrompt))
	return hex.EncodeToString(sum[:])[:8]
}

// InstrumentID identifies the reviewer that produced a row: model, run count, prompt
// digest, implementation, and effort when one is set. Stamped on every row so a later
// reading of the log can tell a change in the code being reviewed from a change in the
// thing doing the reviewing.
//
// No reader splits this string by position, so a fifth segment is safe to append. It
// is appended only when effort is set, which keeps a row from an unconfigured machine
// byte-identical to the rows it already wrote.
func (c Config) InstrumentID() string { return c.InstrumentIDWith("") }

// InstrumentIDWith is InstrumentID under a review addendum. A non-empty digest joins
// the prompt digest as `<prompt>+<addendum>`, inside the one segment, because a
// reader takes a fifth segment for the effort.
func (c Config) InstrumentIDWith(addendumDigest string) string {
	return c.instrumentID(PromptDigest(), InstrumentSuffix, addendumDigest)
}

// instrumentID renders the identity of a reviewer reading the prompt whose digest is
// promptDigest, through the implementation engine names.
func (c Config) instrumentID(promptDigest, engine, addendumDigest string) string {
	digest := promptDigest
	if addendumDigest != "" {
		digest += "+" + addendumDigest
	}
	id := fmt.Sprintf("%s/%d/%s/%s", c.ReviewerModel, c.ReviewerRuns, digest, engine)
	if c.ReviewerEffort != "" {
		id += "/" + c.ReviewerEffort
	}
	return id
}

// InstrumentFields is the same identity by dimension. The string form collapses the
// dimensions, so a reader comparing two of them can answer only "different"; a grader
// that must say WHICH half of the reviewer moved reads this instead.
//
// Provider and model are the reviewer's own answers, so an unconfigured model arrives
// as that reviewer's `<provider>-default` sentinel, never empty and never another
// provider's pin. Effort has no such label: it is the configured one or Steer's
// default, and empty means the provider's default, because the value that default
// resolves to lives inside the provider CLI.
func (c Config) InstrumentFields() map[string]any { return c.InstrumentFieldsWith("") }

// InstrumentFieldsWith is InstrumentFields under a review addendum. The
// `addendum_digest` key is written only when there are entries; a reader takes its
// absence as no addendum.
func (c Config) InstrumentFieldsWith(addendumDigest string) map[string]any {
	return c.instrumentFields(PromptDigest(), InstrumentSuffix, addendumDigest)
}

// instrumentFields is instrumentID by dimension.
func (c Config) instrumentFields(promptDigest, engine, addendumDigest string) map[string]any {
	fields := map[string]any{
		"provider":      c.ReviewerProvider,
		"model":         c.ReviewerModel,
		"effort":        c.ReviewerEffort,
		"runs":          c.ReviewerRuns,
		"prompt_digest": promptDigest,
		"engine":        engine,
	}
	if addendumDigest != "" {
		fields["addendum_digest"] = addendumDigest
	}
	// Written only when the reviewer decides, where a later round's prompt also names
	// the settled findings.
	if c.FinalSay == FinalSayReviewer {
		fields["final_say"] = c.FinalSay
	}
	// Written only for an API reviewer, so a CLI reviewer's fields stay as they were.
	if c.ReviewerEndpoint != "" {
		fields["endpoint"] = c.ReviewerEndpoint
		// The configured mode; each run's ledger entry records the mode that ran.
		if mode := c.ReviewerAPITools; mode != "" && mode != "off" {
			fields["tools"] = mode
		}
	}
	return fields
}

// ReviewerLabel names the panel that ran, for the templates that tell the agent who
// wrote the reviews. It is built from the reviewer's own answers, which NewEngine
// fills, so the label can never name a provider that did not run. A `<provider>-default`
// model is the sentinel for "the CLI's own default", which names no model to a reader.
func (c Config) ReviewerLabel() string {
	provider := strings.TrimSpace(c.ReviewerProvider)
	model := strings.TrimSpace(c.ReviewerModel)
	if provider == "" {
		return "the configured reviewer"
	}
	if model == "" || model == provider+"-default" {
		return "via `" + provider + "`"
	}
	return model + ", via `" + provider + "`"
}
