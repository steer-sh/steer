package branchreview

import (
	"testing"
)

// Covers takes a receipt at HEAD or at HEAD's tree, or a review of HEAD that left
// nothing to rule, as covering HEAD when the review read from the
// merge base the pull request merges from, and no earlier one; anything else
// leaves it needing a review.
func TestCoversReadsReceiptsAndReviewsOfHead(t *testing.T) {
	const repo, head, tree, base = "/r", "h1", "t1", "b1"
	review := func(phase string, unparsed int) Review {
		return Review{ReviewID: "rv", Repo: repo, BaseSHA: base, HeadSHA: head, Phase: phase, Unparsed: unparsed}
	}
	findings := []Review{review(PhaseFindings, 0)}
	for _, tc := range []struct {
		name     string
		reviews  []Review
		receipts []Receipt
		want     string
	}{
		{"nothing recorded", nil, nil, CoverMissing},
		{"ruled at head", findings, []Receipt{{ReviewID: "rv", Repo: repo, RuledHeadSHA: head}}, CoverRuled},
		{"ruled at the tree a rebase kept", findings, []Receipt{{ReviewID: "rv", Repo: repo, RuledHeadSHA: "old", RuledTreeSHA: tree}}, CoverRuled},
		{"a receipt for another head", findings, []Receipt{{ReviewID: "rv", Repo: repo, RuledHeadSHA: "old", RuledTreeSHA: "t0"}}, CoverMissing},
		{"a receipt in another repository", findings, []Receipt{{ReviewID: "rv", Repo: "/other", RuledHeadSHA: head}}, CoverMissing},
		{"a receipt ruled on an unrelated head", findings, []Receipt{{ReviewID: "rv", Repo: repo, RuledHeadSHA: head, HeadElsewhere: true}}, CoverMissing},
		{"a receipt with no review on this machine", nil, []Receipt{{ReviewID: "rv", Repo: repo, RuledHeadSHA: head}}, CoverMissing},
		{"a receipt on a review from a later base", []Review{{ReviewID: "rv", Repo: repo, BaseSHA: "b2", HeadSHA: head, Phase: PhaseFindings}},
			[]Receipt{{ReviewID: "rv", Repo: repo, RuledHeadSHA: head}}, CoverMissing},
		{"clean", []Review{review(PhaseClean, 0)}, nil, CoverReviewed},
		{"skip-empty", []Review{review(PhaseSkipEmpty, 0)}, nil, CoverReviewed},
		{"skip-prose", []Review{review(PhaseSkipProse, 0)}, nil, CoverReviewed},
		{"skip-binary", []Review{review(PhaseSkipBinary, 0)}, nil, CoverReviewed},
		{"ungated", []Review{review(PhaseUngated, 0)}, nil, CoverMissing},
		{"findings without a receipt", findings, nil, CoverMissing},
		{"nitpick without a receipt", []Review{review(PhaseNitpick, 0)}, nil, CoverMissing},
		{"findings with unparsed replies", []Review{review(PhaseFindings, 1)}, nil, CoverReviewed},
		{"nitpick with unparsed replies", []Review{review(PhaseNitpick, 2)}, nil, CoverReviewed},
		{"a clean review of another head", []Review{{ReviewID: "rv", Repo: repo, BaseSHA: base, HeadSHA: "old", Phase: PhaseClean}}, nil, CoverMissing},
		{"a clean review of another repository", []Review{{ReviewID: "rv", Repo: "/other", BaseSHA: base, HeadSHA: head, Phase: PhaseClean}}, nil, CoverMissing},
		{"a clean review from an earlier base", []Review{{ReviewID: "rv", Repo: repo, BaseSHA: "b0", HeadSHA: head, Phase: PhaseClean}}, nil, CoverMissing},
		{"a receipt on a review from an earlier base", []Review{{ReviewID: "rv", Repo: repo, BaseSHA: "b0", HeadSHA: head, Phase: PhaseFindings}},
			[]Receipt{{ReviewID: "rv", Repo: repo, RuledHeadSHA: head}}, CoverMissing},
		{"a clean review from a later base", []Review{{ReviewID: "rv", Repo: repo, BaseSHA: "b2", HeadSHA: head, Phase: PhaseSkipEmpty}}, nil, CoverMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, id := Covers(tc.reviews, tc.receipts, repo, head, tree, base)
			if got != tc.want {
				t.Fatalf("Covers = %q, want %q", got, tc.want)
			}
			if (id != "") != (got != CoverMissing) {
				t.Errorf("review id %q for reason %q", id, got)
			}
		})
	}
}

// Covered counts base..HEAD against the minimum before it reads the store, and
// reads a clean review of HEAD as covering it only from the base the query resolved.
func TestCoveredCountsCommitsThenReadsTheStore(t *testing.T) {
	repo := branchRepo(t)
	dir := t.TempDir()
	head := git(t, repo, "rev-parse", "HEAD")

	c, err := Covered(dir, "testhost", repo, "main", 3)
	if err != nil {
		t.Fatal(err)
	}
	if c.Needed || c.Reason != CoverBelowMin || c.Commits != 2 || c.Head != head {
		t.Fatalf("three needed, two on the branch: %+v", c)
	}

	c, err = Covered(dir, "testhost", repo, "main", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Needed || c.Reason != CoverMissing || c.BaseRef != "main" {
		t.Fatalf("an unreviewed branch at the minimum: %+v", c)
	}

	later := Review{ReviewID: "rv0", Repo: repo, BaseSHA: git(t, repo, "rev-parse", "HEAD~1"), HeadSHA: head, Phase: PhaseClean}
	if err := appendRow(ReviewsFile(dir, "testhost"), "branch review", later); err != nil {
		t.Fatal(err)
	}
	if c, err = Covered(dir, "testhost", repo, "main", 2); err != nil || c.Reason != CoverMissing {
		t.Fatalf("a clean review of HEAD~1..HEAD alone: %+v, %v", c, err)
	}

	row := Review{ReviewID: "rv1", Repo: repo, BaseSHA: c.Base, HeadSHA: head, Phase: PhaseClean}
	if err := appendRow(ReviewsFile(dir, "testhost"), "branch review", row); err != nil {
		t.Fatal(err)
	}
	c, err = Covered(dir, "testhost", repo, "main", 2)
	if err != nil {
		t.Fatal(err)
	}
	if c.Needed || c.Reason != CoverReviewed || c.ReviewID != "rv1" {
		t.Fatalf("a clean review of HEAD: %+v", c)
	}

	if _, err := Covered(dir, "testhost", repo, "nonesuch", 2); err == nil {
		t.Error("a base naming no commit was answered")
	}
}
