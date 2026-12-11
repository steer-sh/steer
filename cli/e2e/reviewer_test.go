//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestReviewerArgvPerProvider checks the argv each adapter builds and the path its
// prompt travels, through steer commit-gate test-reviewer.
//
// pins existing behaviour
func TestReviewerArgvPerProvider(t *testing.T) {
	t.Parallel()
	s := NewSandbox(t)
	for _, provider := range []string{"agy", "claude-code", "codex", "copilot"} {
		t.Run(provider, func(t *testing.T) {
			s.t = t
			s.Reviewer(provider, "model-"+provider, "high", 3, 20)
			s.Script("clean")
			s.MustSteer("commit-gate", "test-reviewer")
			calls := s.Calls()
			if len(calls) != 1 {
				t.Fatalf("test-reviewer made %d calls, want 1", len(calls))
			}
			c := calls[0]
			if c.Provider != providerBinary[provider] || c.Model != "model-"+provider || c.Effort != "high" {
				t.Fatalf("call = %s model %q effort %q, want %s model-%s high",
					c.Provider, c.Model, c.Effort, providerBinary[provider], provider)
			}
			var want []string
			switch provider {
			case "agy":
				if c.Stdin != "" {
					t.Errorf("agy got %d bytes on stdin, want the prompt as the argument after -p", len(c.Stdin))
				}
				want = []string{"--model", "model-agy", "--effort", "high", "--print-timeout", "1m20s",
					"--output-format", "json", "-p", c.Prompt}
			case "claude-code":
				want = []string{"-p", "--output-format", "json", "--no-session-persistence",
					"--safe-mode", "--tools", "Read,Grep,Glob", "--restricted", "--model", "model-claude-code", "--effort", "high"}
			case "codex":
				want = []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "--ignore-user-config", "--sandbox", "read-only",
					"--disable", "hooks", "--disable", "apps", "--model", "model-codex",
					"-c", "model_reasoning_effort=high", "-"}
			case "copilot":
				usage := ""
				if i := slices.Index(c.Argv, "--usage-output-file"); i >= 0 && i+1 < len(c.Argv) {
					usage = c.Argv[i+1]
				}
				want = []string{"-p", c.Prompt, "--output-format", "json", "--no-custom-instructions",
					"--disable-builtin-mcps", "--no-ask-user", "--sync-session=off",
					"--available-tools=view,glob,grep", "--usage-output-file", usage,
					"--deny-tool=shell", "--deny-tool=write", "--deny-tool=memory", "--deny-tool=url",
					"--model", "model-copilot", "--reasoning-effort", "high"}
			}
			if !slices.Equal(c.Argv, want) {
				t.Errorf("argv = %q\nwant   %q", c.Argv, want)
			}
			if !strings.Contains(c.Prompt, "+++ b/stats.py") {
				t.Errorf("the prompt does not carry the sample diff:\n%.300s", c.Prompt)
			}
		})
	}
}

// TestTestReviewerFailsOnEachFailureMode checks that test-reviewer exits 1 and shows
// the reviewer's own output when the reviewer does not answer.
//
// pins existing behaviour
func TestTestReviewerFailsOnEachFailureMode(t *testing.T) {
	t.Parallel()
	cases := []struct{ mode, want string }{
		{"exit", "rc=3 stub: the reviewer crashed"},
		{"auth", "stub: authentication required"},
		{"unknown-model", `stub: unknown model "model-`},
		{"sleep", "no response before the deadline"},
	}
	for _, provider := range []string{"agy", "claude-code", "codex", "copilot"} {
		malformed := "unparseable: {not json"
		empty := "unparseable"
		if provider == "codex" {
			malformed = "lost: I read the change"
			empty = "empty"
		}
		if provider == "copilot" {
			empty = "empty"
		}
		all := append(cases[:len(cases):len(cases)], struct{ mode, want string }{"malformed", malformed},
			struct{ mode, want string }{"empty", empty})
		for _, tc := range all {
			t.Run(provider+"/"+tc.mode, func(t *testing.T) {
				t.Parallel()
				s := NewSandbox(t)
				s.Setenv("STEER_STUB_SLEEP", "10")
				s.Reviewer(provider, "model-"+provider, "", 3, 2)
				s.Script(tc.mode)
				r := s.Steer("commit-gate", "test-reviewer")
				if r.Code != 1 {
					t.Fatalf("test-reviewer exited %d on %s, want 1:\n%s", r.Code, tc.mode, r.Output())
				}
				out := strings.Join(strings.Fields(r.Output()), " ")
				if !strings.Contains(out, "The reviewer did not answer.") || !strings.Contains(out, tc.want) {
					t.Errorf("output does not name %q:\n%s", tc.want, r.Output())
				}
			})
		}
	}
}

// TestTestReviewerWithNoReviewerOnPath checks the answer when the configured reviewer
// CLI is not installed.
//
// pins existing behaviour
func TestTestReviewerWithNoReviewerOnPath(t *testing.T) {
	t.Parallel()
	s := NewSandbox(t, WithoutStubs())
	for _, provider := range []string{"agy", "claude-code", "codex", "copilot"} {
		t.Run(provider, func(t *testing.T) {
			s.t = t
			s.Reviewer(provider, "", "", 3, 5)
			r := s.Steer("commit-gate", "test-reviewer")
			if r.Code != 1 {
				t.Fatalf("test-reviewer exited %d with no %s on PATH, want 1:\n%s", r.Code, provider, r.Output())
			}
			if out := r.Output(); !strings.Contains(out, "The reviewer did not answer.") ||
				!strings.Contains(out, fmt.Sprintf("%q", providerBinary[provider])) {
				t.Errorf("output does not name the missing %s executable:\n%s", providerBinary[provider], out)
			}
		})
	}
}

// TestReviewRowsRecordEachCLIRunsUsage checks that a review row's reviewer_runs
// entries carry the usage each CLI's reply reported, normalized so input counts the
// cached part.
//
// pins existing behaviour
func TestReviewRowsRecordEachCLIRunsUsage(t *testing.T) {
	t.Parallel()
	want := map[string]map[string]any{
		"agy":         {"input_tokens": float64(1200), "cached_input_tokens": float64(0), "output_tokens": float64(30)},
		"claude-code": {"input_tokens": float64(1202), "cached_input_tokens": float64(600), "output_tokens": float64(30), "cost_usd": 0.01},
		"codex":       {"input_tokens": float64(1200), "cached_input_tokens": float64(600), "output_tokens": float64(30)},
		"copilot":     {"input_tokens": float64(1200), "cached_input_tokens": float64(600), "output_tokens": float64(30)},
	}
	for provider, fields := range want {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			s := NewSandbox(t)
			s.Reviewer(provider, "model-"+provider, "", 2, 20)
			g := armNativeGate(s, "claude-code", ".claude/settings.json", "commit-gate review")
			s.Script("clean")
			s.StageCode("mod.py")
			if r := g.Hook("git commit -m 'add mod'", s.Repo); r.Denied() {
				t.Fatalf("a clean review denied the commit:\n%s", r.Text())
			}
			rows := s.LedgerRows()
			if len(rows) != 1 {
				t.Fatalf("ledger rows = %v, want one", rows)
			}
			runs, _ := rows[0]["reviewer_runs"].([]any)
			if len(runs) != 2 {
				t.Fatalf("reviewer_runs = %v, want two entries", rows[0]["reviewer_runs"])
			}
			for _, run := range runs {
				usage, _ := run.(map[string]any)["usage"].(map[string]any)
				for k, v := range fields {
					if usage[k] != v {
						t.Errorf("usage[%s] = %v, want %v (usage %v)", k, usage[k], v, usage)
					}
				}
				if _, ok := fields["cost_usd"]; !ok && usage["cost_usd"] != nil {
					t.Errorf("a provider that reports no cost recorded one: %v", usage)
				}
			}
		})
	}
}
