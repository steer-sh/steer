package statusline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/claude"
)

func TestRenderNamesTheMostUrgentItem(t *testing.T) {
	cases := []struct {
		name string
		in   Inputs
		want string
	}{
		{
			name: "an unarmed gate outranks everything else",
			in:   Inputs{Armed: false, Model: "gemini-3.7-flash-high", Runs: 3, Decisions: 4, Observed: true},
			want: "steer ✕ gate off → steer commit-gate install",
		},
		{
			name: "decisions outrank the status word",
			in:   Inputs{Armed: true, Model: "gemini-3.7-flash-high", Runs: 3, Decisions: 2, Observed: true},
			want: "steer ⏻ 3×gemini-3.7-flash-high · 2 pending decisions → /steer-report",
		},
		{
			name: "one decision carries the singular noun",
			in:   Inputs{Armed: true, Model: "claude-opus-5", Runs: 1, Decisions: 1, Observed: true},
			want: "steer ⏻ 1×claude-opus-5 · 1 pending decision → /steer-report",
		},
		{
			name: "an armed gate with no ledger row has never fired",
			in:   Inputs{Armed: true, Model: "gemini-3.7-flash-high", Runs: 3, Observed: false},
			want: "steer ⏻ 3×gemini-3.7-flash-high · never fired",
		},
		{
			name: "healthy needs an observed row",
			in:   Inputs{Armed: true, Model: "gemini-3.7-flash-high", Runs: 3, Observed: true},
			want: "steer ⏻ 3×gemini-3.7-flash-high · healthy",
		},
		{
			name: "the round limit and a configured effort follow the reviewer",
			in:   Inputs{Armed: true, Model: "gpt-6.1-terra", Runs: 3, Effort: "high", Rounds: 4, Decisions: 5, Observed: true},
			want: "steer ⏻ 3×gpt-6.1-terra @ high · 4 rounds · 5 pending decisions → /steer-report",
		},
		{
			name: "one round carries the singular noun",
			in:   Inputs{Armed: true, Model: "claude-opus-5", Runs: 1, Rounds: 1, Observed: true},
			want: "steer ⏻ 1×claude-opus-5 · 1 round · healthy",
		},
		{
			name: "an armed gate that does not review outranks decisions and health",
			in: Inputs{Armed: true, Model: "claude-opus-5", Runs: 3, Rounds: 4, Decisions: 2, Observed: true,
				Trouble: "reviewer cannot run", TroubleFix: "steer status"},
			want: "steer ⚠ reviewer cannot run → steer status",
		},
		{
			name: "an unarmed gate outranks a reviewer that cannot run",
			in:   Inputs{Armed: false, Trouble: "reviewer cannot run", TroubleFix: "steer status"},
			want: "steer ✕ gate off → steer commit-gate install",
		},
		{
			name: "an unknown reviewer leaves the label off rather than guessing",
			in:   Inputs{Armed: true, Observed: true},
			want: "steer ⏻ healthy",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Render(tc.in); got != tc.want {
				t.Errorf("Render() = %q, want %q", got, tc.want)
			}
		})
	}
}

// A row that claims health over a gate that never fired makes exactly the claim the
// arming posture exists to refuse.
func TestHealthyIsWithheldUntilTheLedgerHoldsARow(t *testing.T) {
	row := Render(Inputs{Armed: true, Model: "claude-opus-5", Runs: 3, Observed: false})
	if strings.Contains(row, "healthy") {
		t.Errorf("Render() claimed health with no observed row: %q", row)
	}
}

// The version is what distinguishes one reviewer from the next — 3.5 flash and 3.8
// flash are different instruments — so the model is printed as configured.
func TestTheReviewerLabelKeepsTheWholeModelID(t *testing.T) {
	for _, model := range []string{
		"gemini-3.7-flash-high",
		"claude-opus-5",
		"claude-haiku-4-5-20251001",
		"my-org/fine-tuned-review-model-v2",
	} {
		row := Render(Inputs{Armed: true, Model: model, Runs: 3, Observed: true})
		if !strings.Contains(row, "3×"+model) {
			t.Errorf("Render() = %q, want it to carry 3×%s", row, model)
		}
	}
}

func TestTheReviewerLabelIsOmittedWhenItIsUnknown(t *testing.T) {
	for _, in := range []Inputs{
		{Armed: true, Runs: 3, Observed: true},
		{Armed: true, Model: "claude-opus-5", Observed: true},
		{Armed: true, Model: "   ", Runs: 3, Observed: true},
	} {
		if got := Render(in); got != "steer ⏻ healthy" {
			t.Errorf("Render(%+v) = %q, want the reviewer omitted", in, got)
		}
	}
}

// A number with no noun names nothing the reader can act on.
func TestEveryCountCarriesItsNoun(t *testing.T) {
	for _, n := range []int{1, 2, 17} {
		if got := decisionsPhrase(n); !strings.Contains(got, "decision") {
			t.Errorf("decisionsPhrase(%d) = %q, want a noun", n, got)
		}
	}
}

// TestCollectNamesTheModelTheConfiguredProviderRuns reads the reviewer through the
// settings file, where each provider reports its own default model, and the effort
// that runs beside it.
func TestCollectNamesTheModelTheConfiguredProviderRuns(t *testing.T) {
	cases := []struct {
		name, reviewer, want, effort string
	}{
		{"a configured model", `{"provider":"claude-code","model":"claude-sonnet-5-5"}`, "claude-sonnet-5-5", ""},
		{"Steer's default for the provider", `{"provider":"codex"}`, "gpt-6.1-terra", "low"},
		{"the CLI's own default", `{"provider":"agy"}`, "agy", ""},
		{"no reviewer for an unknown provider", `{"provider":"nonesuch"}`, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("COMMIT_GATE_MODEL", "")
			t.Setenv("COMMIT_GATE_EFFORT", "")
			dir := filepath.Join(home, ".steer")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			doc := `{"reviewer":` + tc.reviewer + `}`
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(doc), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := Collect(); got.Model != tc.want || got.Effort != tc.effort {
				t.Fatalf("Collect() = %q @ %q; want %q @ %q", got.Model, got.Effort, tc.want, tc.effort)
			}
		})
	}
}

// TestRenderLeadsWithARemovedPlugin: hooks that outlive their plugin outrank every
// other item, because nothing else on screen says Steer is still active.
func TestRenderLeadsWithARemovedPlugin(t *testing.T) {
	got := Render(Inputs{Armed: true, Decisions: 3, RemovedPlugin: "Codex",
		UninstallCommand: "~/.steer/bin/steer uninstall --harness codex --apply"})
	if !strings.Contains(got, "Codex plugin removed") || !strings.Contains(got, "uninstall --harness codex --apply") {
		t.Errorf("row = %q", got)
	}
}

// writeHome gives a test its own home holding a Steer config and, when gateTimeout
// is above zero, a global Claude Code commit gate registered with that timeout.
func writeHome(t *testing.T, config string, gateTimeout int) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("COMMIT_GATE_MODEL", "")
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join(home, ".steer"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".steer", "config.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if gateTimeout > 0 {
		if err := claude.RegisterCommitGateHook(claude.GlobalScope, "steer commit-gate review", gateTimeout); err != nil {
			t.Fatal(err)
		}
	}
}

// An armed gate whose provider resolves to no reviewer reviews nothing, so the row
// says so where it otherwise printed a status word.
func TestCollectReportsAReviewerThatCannotRun(t *testing.T) {
	writeHome(t, `{"reviewer":{"provider":"nonesuch"}}`, 3600)
	row := Render(Collect())
	if want := "steer ⚠ reviewer cannot run → steer status"; row != want {
		t.Errorf("row = %q, want %q", row, want)
	}
}

// A harness timeout under the one the reviewer timeout needs stops a slow review, and
// its commit lands unreviewed.
func TestCollectReportsAGateTimeoutShorterThanAReview(t *testing.T) {
	writeHome(t, `{"reviewer":{"provider":"codex","timeout":600}}`, 120)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	row := Render(Collect())
	want := "steer ⚠ hook timeout 120s, a review may take 660s → steer commit-gate install --harness claude-code --scope global"
	if row != want {
		t.Errorf("row = %q, want %q", row, want)
	}
}

func TestCollectCarriesTheEffortAndTheRoundLimit(t *testing.T) {
	writeHome(t, `{"reviewer":{"provider":"codex","effort":"high","rounds":2}}`, 0)
	in := Collect()
	if in.Effort != "high" || in.Rounds != 2 {
		t.Errorf("Collect() effort %q rounds %d; want high and 2", in.Effort, in.Rounds)
	}
}
