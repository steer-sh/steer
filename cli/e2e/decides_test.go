//go:build e2e

package e2e

import (
	"regexp"
	"strings"
	"testing"
)

var refuseRe = regexp.MustCompile(`commit-gate refuse (\S+) (R\d+-\d+)`)

// TestReviewerDecidesThroughTheRefuseCommand drives a refusal through the installed
// command: an unanswered retry is blocked without a reviewer call, an upheld refusal
// is final, and a withdrawn one lets the same diff commit.
//
// pins existing behaviour
func TestReviewerDecidesThroughTheRefuseCommand(t *testing.T) {
	t.Parallel()
	for _, ruling := range []string{"stands", "withdrawn"} {
		t.Run(ruling, func(t *testing.T) {
			t.Parallel()
			s, g := reviewSandbox(t)
			s.MustSteer("config", "set", "reviewer.runs", "1")
			s.MustSteer("config", "set", "reviewer.final_say", "reviewer")
			s.Script("finding", ruling)
			s.StageCode("mod.py")
			const commit = "git commit -m 'add mod'"
			m := refuseRe.FindStringSubmatch(g.Hook(commit, s.Repo).Text())
			if m == nil {
				t.Fatal("the block names no refuse command")
			}
			if r := g.Hook(commit, s.Repo); !r.Denied() || len(s.Calls()) != 1 {
				t.Fatalf("an unanswered retry: %d calls\n%s", len(s.Calls()), r.Text())
			}
			s.MustSteer("commit-gate", "refuse", m[1], m[2], "mod.py:1 is right")
			r := g.Hook(commit, s.Repo)
			if r.Denied() != (ruling == "stands") || len(s.Calls()) != 2 {
				t.Fatalf("after the ruling: %d calls\n%s", len(s.Calls()), r.Text())
			}
			again := s.Steer("commit-gate", "refuse", m[1], m[2], "again")
			if again.Code == 0 || (ruling == "stands" && !strings.Contains(again.Output(), "final")) {
				t.Errorf("a second refusal exited %d:\n%s", again.Code, again.Output())
			}
		})
	}
}
