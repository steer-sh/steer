package mine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// readThen writes a state directory whose read set holds the findings of past, and
// whose ledger holds past followed by later.
func readThen(t *testing.T, records []Record, past, later [][]map[string]any) string {
	t.Helper()
	before := findingsDir(t, records, past...)
	findingsOut(t, before, FindingsOpts{Kind: "accepted", Undecided: true})
	markRead(t, before)
	dir := findingsDir(t, records, append(append([][]map[string]any{}, past...), later...)...)
	carryRead(t, before, dir)
	return dir
}

func searchOut(t *testing.T, dir string, queries ...string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Search(&buf, dir, SearchOpts{Kind: "accepted", Queries: queries}); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// closestTexts are the texts the undecided JSON dump lists under the finding text.
func closestTexts(t *testing.T, dir, text string) []string {
	t.Helper()
	var doc struct {
		Chains []struct {
			Findings []RenderedFinding `json:"findings"`
		} `json:"chains"`
	}
	if err := json.Unmarshal([]byte(findingsOut(t, dir, FindingsOpts{Kind: "accepted", Undecided: true, JSON: true})), &doc); err != nil {
		t.Fatal(err)
	}
	for _, ch := range doc.Chains {
		for _, f := range ch.Findings {
			if f.Text == text {
				var out []string
				for _, p := range f.Closest {
					out = append(out, p.Text)
				}
				return out
			}
		}
	}
	t.Fatalf("the dump does not hold %q", text)
	return nil
}

func TestANewFindingListsTheReadFindingsThatShareItsRareWords(t *testing.T) {
	dir := readThen(t,
		[]Record{reviewRecord("known", "covered", "defect", "active")},
		[][]map[string]any{
			{c("the parser drops a flag")},
			{c("the parser loses a comment")},
			{c("an unreadable ledger looked empty"), c("the button hides")},
			{c("an unreadable ledger is covered by a class")},
		},
		[][]map[string]any{{c("the parser took an unreadable ledger as valid"), c("its sibling names an unreadable ledger")}})

	got := closestTexts(t, dir, "the parser took an unreadable ledger as valid")
	if len(got) != 3 || got[0] != "an unreadable ledger looked empty" {
		t.Errorf("want the three read findings that share a word, the one sharing two rare words first, without its own chain or a covered finding; got %q", got)
	}
	if got := closestTexts(t, dir, "the button hides"); got != nil {
		t.Errorf("a finding a pass read gets no list; got %q", got)
	}
}

// TestAChainThatGainsAFindingKeepsItsReadOnes checks a chain that holds a read finding
// and an unread one: the read one gets no list, is no partner of its own chain, and
// stays a partner for another chain.
func TestAChainThatGainsAFindingKeepsItsReadOnes(t *testing.T) {
	past := [][]map[string]any{{c("an old parser defect")}, {c("a parser defect read before")}}
	before := findingsDir(t, nil, past...)
	findingsOut(t, before, FindingsOpts{Kind: "accepted", Undecided: true})
	markRead(t, before)
	// The second chain gains a finding, as a late ledger adds one.
	dir := findingsDir(t, nil, past[0], append(past[1], c("a parser defect added late")),
		[]map[string]any{c("one more defect read before")})
	carryRead(t, before, dir)
	if got := closestTexts(t, dir, "a parser defect added late"); len(got) != 1 || got[0] != "an old parser defect" {
		t.Errorf("the new finding lists the read chain and not its own; got %q", got)
	}
	if got := closestTexts(t, dir, "a parser defect read before"); got != nil {
		t.Errorf("the read finding in the same chain gets no list; got %q", got)
	}
	if got := closestTexts(t, dir, "one more defect read before"); len(got) != 2 || got[0] != "a parser defect read before" {
		t.Errorf("another chain's new finding lists the read finding of the mixed chain first; got %q", got)
	}
}

func TestTheClosestListAndASearchStayBoundedAsTheHistoryGrows(t *testing.T) {
	var past [][]map[string]any
	for i := range 3 * searchShown {
		past = append(past, []map[string]any{c(fmt.Sprintf("parser defect number%d", i))})
	}
	dir := readThen(t, nil, past, [][]map[string]any{{c("another parser defect")}})
	if got := closestTexts(t, dir, "another parser defect"); len(got) != closestShown {
		t.Errorf("the dump lists %d, got %d", closestShown, len(got))
	}
	if got := strings.Count(searchOut(t, dir, "parser"), "[ACCEPTED]"); got != searchShown {
		t.Errorf("a search lists %d, got %d", searchShown, got)
	}
}

func TestSearchListsAFindingUnderItsFirstSearchOnly(t *testing.T) {
	dir := readThen(t, nil,
		[][]map[string]any{{c("an unreadable ledger looked empty")}, {c("a corrupt ledger looked valid")}},
		[][]map[string]any{{c("a new unreadable ledger")}})
	out := searchOut(t, dir, "unreadable", "ledger")
	first, second, ok := strings.Cut(out, "=== ledger: 1 finding(s)")
	if !ok || !strings.Contains(first, "an unreadable ledger looked empty") || !strings.Contains(second, "a corrupt ledger looked valid") {
		t.Errorf("the second search must list only what the first did not:\n%s", out)
	}
	if strings.Contains(out, "a new unreadable ledger") {
		t.Errorf("a finding no pass read is read in the new section, not searched:\n%s", out)
	}
}

func TestSearchWithNoReadRecordedCoversEveryUndecidedFinding(t *testing.T) {
	dir := findingsDir(t, nil, []map[string]any{c("an unreadable ledger looked empty")})
	if out := searchOut(t, dir, "unreadable"); !strings.Contains(out, "an unreadable ledger looked empty") || !strings.Contains(out, "no earlier pass recorded a read") {
		t.Errorf("want the finding and the missing read named:\n%s", out)
	}
}

func TestSearchRefusesAQueryWithNoWord(t *testing.T) {
	dir := findingsDir(t, nil, []map[string]any{c("a defect")})
	err := Search(&bytes.Buffer{}, dir, SearchOpts{Kind: "accepted", Queries: []string{"a defect", "the 42"}})
	if err == nil || !strings.Contains(err.Error(), `"the 42"`) {
		t.Errorf("the error must name the search that holds no word; got %v", err)
	}
}

func TestAFindingCaughtAfterAnInstallIsNoPartner(t *testing.T) {
	dir := branchFindingsDir(t, []Record{installedAt("fix", "handle", 4000)}, "the branch leaks a handle")
	findingsOut(t, dir, FindingsOpts{Kind: "accepted", Undecided: true})
	markRead(t, dir)
	if out := searchOut(t, dir, "branch leaks a commit defect"); strings.Contains(out, "the branch leaks a handle") || !strings.Contains(out, "a commit defect no class names") {
		t.Errorf("a search leaves out the finding an installed fix caught, and only it:\n%s", out)
	}
}

func TestSearchFailsOnAReadSetThatDoesNotParse(t *testing.T) {
	dir := findingsDir(t, nil, []map[string]any{c("an unreadable ledger looked empty")})
	if err := os.WriteFile(FindingsReadPath(dir), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := Search(&out, dir, SearchOpts{Kind: "accepted", Queries: []string{"unreadable"}})
	if err == nil || !strings.Contains(err.Error(), FindingsReadPath(dir)) || out.Len() > 0 {
		t.Errorf("a damaged read set is an error that names the file, not a missing read; got %v and %q", err, out.String())
	}
}
