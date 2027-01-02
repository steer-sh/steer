package mine

import (
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
)

// closestShown is how many read findings the undecided dump lists under a new one.
const closestShown = 10

// searchShown is how many findings one Search query lists.
const searchShown = 30

// PastFinding is one undecided finding as a ranking by shared words returns it.
type PastFinding struct {
	Date    string `json:"date"`
	StartTS any    `json:"start_ts"`
	Repo    string `json:"repo"`
	Verdict string `json:"verdict"`
	Text    string `json:"text"`

	// chain is the index of the finding's chain in the list it was read from.
	chain int
}

func (p PastFinding) String() string {
	return fmt.Sprintf("%s  ts=%s  repo=%s  [%s] %s", p.Date, pyStr(p.StartTS), p.Repo, p.Verdict, p.Text)
}

// pastFindings lists the findings of kind in chains that can found a new class.
// labels names each chain's repository. A non-nil read keeps only the findings
// whose FindingKey it holds.
func pastFindings(chains []Chain, labels []string, deciding []Deciding, kind string, read map[string]bool) []PastFinding {
	var out []PastFinding
	for i, ch := range chains {
		for _, f := range renderFindings(ch, filterFindings(ch.Findings, kind), deciding, true) {
			if !f.candidate() || (read != nil && !read[FindingKey(ch, f.Finding)]) {
				continue
			}
			out = append(out, PastFinding{
				Date:    stamp(numFloat(ch.StartTS)),
				StartTS: ch.StartTS,
				Repo:    labels[i],
				Verdict: verdictLabel(f.Finding),
				Text:    f.Text,
				chain:   i,
			})
		}
	}
	return out
}

// wordIndex ranks findings by the words they share with a text.
type wordIndex struct {
	findings []PastFinding
	terms    [][]string
	weight   map[string]float64
}

// indexWords weighs each word of findings by its rarity among them.
func indexWords(findings []PastFinding) *wordIndex {
	ix := &wordIndex{findings: findings, weight: map[string]float64{}}
	carrying := map[string]int{}
	for _, f := range findings {
		terms := Terms(f.Text)
		ix.terms = append(ix.terms, terms)
		for _, t := range terms {
			carrying[t]++
		}
	}
	for t, n := range carrying {
		ix.weight[t] = math.Log(float64(len(findings)+1) / (float64(n) + 0.5))
	}
	return ix
}

// ofChain is the set of indexed findings that belong to chain.
func (ix *wordIndex) ofChain(chain int) map[int]bool {
	out := map[int]bool{}
	for i, f := range ix.findings {
		if f.chain == chain {
			out[i] = true
		}
	}
	return out
}

// closest returns up to n findings that share a word with text, closest first, and
// adds them to listed. It skips the findings listed already holds. The score is the
// cosine of the two texts' weighted words; a tie keeps the order of the index.
func (ix *wordIndex) closest(text string, n int, listed map[int]bool) []PastFinding {
	asked := map[string]bool{}
	for _, t := range Terms(text) {
		asked[t] = true
	}
	score := map[int]float64{}
	var order []int
	for i, terms := range ix.terms {
		if listed[i] {
			continue
		}
		var shared, length float64
		for _, t := range terms {
			w := ix.weight[t]
			length += w * w
			if asked[t] {
				shared += w * w
			}
		}
		if shared > 0 {
			score[i] = shared / math.Sqrt(length)
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return score[order[a]] > score[order[b]] })
	if len(order) > n {
		order = order[:n]
	}
	out := make([]PastFinding, 0, len(order))
	for _, i := range order {
		listed[i] = true
		out = append(out, ix.findings[i])
	}
	return out
}

// SearchOpts are the flags of `fix search`.
type SearchOpts struct {
	Ledger  string
	Kind    string
	Queries []string
}

// Search lists, for each query, the undecided findings that share the most words
// with it. It covers the findings a /steer-report pass read, or every undecided
// finding when no pass recorded a read. A finding is listed under one query only.
func Search(w io.Writer, stateDir string, o SearchOpts) error {
	for _, q := range o.Queries {
		if len(Terms(q)) == 0 {
			return fmt.Errorf("%q holds no word to search for: use words of three letters or more that name the mistake", q)
		}
	}
	if len(o.Queries) == 0 {
		return errors.New("name at least one search")
	}
	chains, records, err := reviewCorpus(stateDir, o.Ledger, false)
	if err != nil {
		return err
	}
	sets, err := readKeySets(FindingsReadPath(stateDir))
	if err != nil {
		return fmt.Errorf("cannot tell which findings an earlier pass read: %w", err)
	}
	read, recorded := sets[o.Kind]
	pool := pastFindings(chains, repoLabels(chains), DecidingClasses(records), o.Kind, read)
	scope := "an earlier pass read"
	if !recorded {
		scope = "no class decides; no earlier pass recorded a read"
	}
	ew := &errWriter{w: w}
	fmt.Fprintf(ew, "# searched %d %s finding(s) %s\n", len(pool), o.Kind, scope)
	fmt.Fprintf(ew, "# each search lists at most %d, closest first, and leaves out what a search above it listed\n", searchShown)
	ix, listed := indexWords(pool), map[int]bool{}
	for _, q := range o.Queries {
		found := ix.closest(q, searchShown, listed)
		fmt.Fprintf(ew, "\n=== %s: %d finding(s)\n", strings.Join(strings.Fields(q), " "), len(found))
		for _, f := range found {
			fmt.Fprintln(ew, f)
		}
	}
	return ew.err
}
