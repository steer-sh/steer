package branchreview

import (
	"errors"
	"strconv"
	"strings"

	"github.com/steer-sh/steer-cli/internal/gate"
)

// The reasons a Coverage gives.
const (
	// CoverOff: the before-PR gate is off, so no pull request waits for a review.
	CoverOff = "off"
	// CoverBelowMin: the branch has fewer commits since its base than the minimum.
	CoverBelowMin = "below-min-commits"
	// CoverReviewed: a review of HEAD left nothing to rule on.
	CoverReviewed = "reviewed"
	// CoverRuled: a ruling receipt was recorded at HEAD or at HEAD's tree.
	CoverRuled = "ruled"
	// CoverMissing: nothing covers HEAD, so it needs a branch review.
	CoverMissing = "not-covered"
)

// Coverage says whether HEAD of a repository needs a branch review before a pull
// request, and why.
type Coverage struct {
	Needed     bool   `json:"needed"`
	Reason     string `json:"reason"`
	Repo       string `json:"repo"`
	BaseRef    string `json:"base_ref"`
	Base       string `json:"base"`
	Head       string `json:"head"`
	Commits    int    `json:"commits"`
	MinCommits int    `json:"min_commits"`
	// ReviewID names the review that covers HEAD, or whose receipt does.
	ReviewID string `json:"review_id,omitempty"`
}

// Covered reads whether HEAD of repo needs a branch review: not when base..HEAD
// holds fewer than minCommits commits, nor when the host's store in dir records a
// review or receipt that covers it (Covers), with git deciding which review bases
// the base descends from. It reads git and the store and runs
// no reviewer.
func Covered(dir, host, repo, baseRef string, minCommits int) (Coverage, error) {
	ref, base, err := ResolveBase(repo, baseRef)
	if err != nil {
		return Coverage{}, err
	}
	head, err := revParse(repo, "HEAD")
	if err != nil {
		return Coverage{}, err
	}
	out, ok := gitOut(repo, "rev-list", "--count", base+"..HEAD")
	count, convErr := strconv.Atoi(out)
	if !ok || convErr != nil {
		return Coverage{}, errors.New("git could not count the commits since the base")
	}
	c := Coverage{Repo: repo, BaseRef: ref, Base: base, Head: head, Commits: count, MinCommits: minCommits}
	if count < minCommits {
		c.Reason = CoverBelowMin
		return c, nil
	}
	tree, err := revParse(repo, "HEAD^{tree}")
	if err != nil {
		return Coverage{}, err
	}
	reviews, err := LoadReviews(dir, host)
	if err != nil {
		return Coverage{}, err
	}
	receipts, err := LoadReceipts(dir, host)
	if err != nil {
		return Coverage{}, err
	}
	fromBase := func(reviewBase, base string) bool {
		if reviewBase == base {
			return true
		}
		_, ok := gate.Git(repo, gitWait, "merge-base", "--is-ancestor", reviewBase, base)
		return ok
	}
	c.Reason, c.ReviewID = Covers(reviews, receipts, repo, head, tree, base, fromBase)
	c.Needed = c.Reason == CoverMissing
	return c, nil
}

// Covers names what covers head of repo (tree tree, base base) and its review: a
// receipt ruled at head or tree and not head_elsewhere, else a review of head that
// leavesNothingToRule. Either review's base must be base or, per fromBase, an
// ancestor of it. It returns CoverMissing and "" when nothing covers head.
func Covers(reviews []Review, receipts []Receipt, repo, head, tree, base string,
	fromBase func(reviewBase, base string) bool) (string, string) {
	byID := map[string]Review{}
	for _, r := range reviews {
		byID[r.ReviewID] = r
	}
	spans := func(r Review) bool {
		return r.Repo == repo && r.BaseSHA != "" && fromBase(r.BaseSHA, base)
	}
	for i := len(receipts) - 1; i >= 0; i-- {
		r := receipts[i]
		if r.Repo != repo || r.HeadElsewhere || !(r.RuledHeadSHA == head || (tree != "" && r.RuledTreeSHA == tree)) {
			continue
		}
		if review, ok := byID[r.ReviewID]; ok && spans(review) {
			return CoverRuled, r.ReviewID
		}
	}
	for i := len(reviews) - 1; i >= 0; i-- {
		r := reviews[i]
		if r.HeadSHA == head && r.leavesNothingToRule() && spans(r) {
			return CoverReviewed, r.ReviewID
		}
	}
	return CoverMissing, ""
}

// leavesNothingToRule reports a review that needs no receipt to cover its head.
func (r Review) leavesNothingToRule() bool {
	switch r.Phase {
	case PhaseClean, PhaseSkipEmpty, PhaseSkipProse, PhaseSkipBinary:
		return true
	case PhaseFindings, PhaseNitpick:
		return r.Unparsed > 0
	}
	return false
}

func revParse(repo, rev string) (string, error) {
	out, ok := gitOut(repo, "rev-parse", "--verify", "--quiet", rev)
	if !ok || out == "" {
		return "", errors.New("git could not read " + rev)
	}
	return out, nil
}

func gitOut(repo string, args ...string) (string, bool) {
	out, ok := gate.Git(repo, gitWait, args...)
	return strings.TrimSpace(out), ok
}
