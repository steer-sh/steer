package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/steer-sh/steer-cli/internal/config"
	"github.com/steer-sh/steer-cli/internal/gate"
	"github.com/steer-sh/steer-cli/internal/gate/reviewers"
	"github.com/steer-sh/steer-cli/internal/settings"
)

func TestBuildReviewerGivesConfiguredCodexItsOwnDefault(t *testing.T) {
	oldProvider, oldModel := commitGateProvider, commitGateModel
	commitGateProvider, commitGateModel = "", ""
	t.Cleanup(func() {
		commitGateProvider, commitGateModel = oldProvider, oldModel
	})

	cfg := gate.Defaults()
	cfg.ReviewerProvider = "codex"
	reviewer, err := buildReviewer(cfg)
	if err != nil {
		t.Fatalf("buildReviewer: %v", err)
	}
	if reviewer.Name() != "codex" || reviewer.ModelLabel() != "gpt-6.1-terra" {
		t.Fatalf("reviewer = %s/%s; want codex/gpt-6.1-terra",
			reviewer.Name(), reviewer.ModelLabel())
	}
}

func TestBuildReviewerProviderFlagOverridesConfiguredProvider(t *testing.T) {
	oldProvider, oldModel := commitGateProvider, commitGateModel
	commitGateProvider, commitGateModel = "claude-code", ""
	t.Cleanup(func() {
		commitGateProvider, commitGateModel = oldProvider, oldModel
	})

	cfg := gate.Defaults()
	cfg.ReviewerProvider = "codex"
	cfg.ReviewerModelOverride = "configured-model"
	reviewer, err := buildReviewer(cfg)
	if err != nil {
		t.Fatalf("buildReviewer: %v", err)
	}
	if reviewer.Name() != "claude-code" || reviewer.ModelLabel() != "configured-model" {
		t.Fatalf("reviewer = %s/%s; want claude-code/configured-model",
			reviewer.Name(), reviewer.ModelLabel())
	}
}

func TestResolvedGateConfigNamesTheModelThatWouldRun(t *testing.T) {
	oldProvider, oldModel := commitGateProvider, commitGateModel
	commitGateProvider, commitGateModel = "codex", ""
	t.Cleanup(func() {
		commitGateProvider, commitGateModel = oldProvider, oldModel
	})
	// gateConfig reads the operator's real settings file otherwise. USERPROFILE is
	// what os.UserHomeDir reads on Windows.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("COMMIT_GATE_MODEL", "")

	// A status view reads ReviewerModel. Without resolution it holds the default
	// provider's model, so every render target names a Claude model under Codex.
	if pin := gateConfig().ReviewerModel; pin != "claude-sonnet-5-6" {
		t.Fatalf("unresolved ReviewerModel = %q; want the shipped pin", pin)
	}
	resolved, _, err := resolvedGateConfig()
	if err != nil {
		t.Fatalf("resolvedGateConfig: %v", err)
	}
	if got := resolved.ReviewerModel; got != "gpt-6.1-terra" {
		t.Fatalf("resolved ReviewerModel = %q; want gpt-6.1-terra", got)
	}
}

func TestResolvedGateConfigStampsTheConfiguredModelUnderAnUnknownProvider(t *testing.T) {
	oldProvider, oldModel := commitGateProvider, commitGateModel
	commitGateProvider, commitGateModel = "", ""
	t.Cleanup(func() {
		commitGateProvider, commitGateModel = oldProvider, oldModel
	})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("COMMIT_GATE_MODEL", "")

	// The settings file is the path under test. COMMIT_GATE_MODEL would write
	// ReviewerModel itself, so a test driven by it passes without the fallback.
	if err := os.MkdirAll(filepath.Join(home, ".steer"), 0o755); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	settings := `{"reviewer":{"provider":"nonesuch","model":"operator-model"}}`
	if err := os.WriteFile(filepath.Join(home, ".steer", "config.json"), []byte(settings), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, reviewer, err := resolvedGateConfig()
	if err == nil || reviewer != nil {
		t.Fatalf("resolvedGateConfig = %v, %v; want an error and no reviewer", reviewer, err)
	}
	// A snapshot renders this value. Steer's own pin under a provider the operator
	// never named would report a model that cannot run.
	if cfg.ReviewerModel != "operator-model" {
		t.Fatalf("ReviewerModel = %q; want the configured model", cfg.ReviewerModel)
	}
}

func TestBuildReviewerCarriesEffortToEachProvider(t *testing.T) {
	oldProvider, oldModel, oldEffort := commitGateProvider, commitGateModel, commitGateEffort
	commitGateProvider, commitGateModel, commitGateEffort = "", "", ""
	t.Cleanup(func() {
		commitGateProvider, commitGateModel, commitGateEffort = oldProvider, oldModel, oldEffort
	})

	cfg := gate.Defaults()
	cfg.ReviewerEffort = "high"
	for provider, want := range map[string]string{"agy": "high", "codex": "high", "claude-code": "high"} {
		cfg.ReviewerProvider = provider
		reviewer, err := buildReviewer(cfg)
		if err != nil {
			t.Fatalf("buildReviewer %s: %v", provider, err)
		}
		var got string
		switch r := reviewer.(type) {
		case *reviewers.Agy:
			got = r.Effort
		case *reviewers.Codex:
			got = r.Effort
		case *reviewers.ClaudeCode:
			got = r.Effort
		}
		if got != want {
			t.Errorf("%s effort = %q; want %q", provider, got, want)
		}
	}
}

func TestEffortAndRunsFlagsOutrankTheSettingsFile(t *testing.T) {
	oldEffort, oldRuns := commitGateEffort, commitGateRuns
	commitGateEffort, commitGateRuns = "high", 2
	t.Cleanup(func() { commitGateEffort, commitGateRuns = oldEffort, oldRuns })

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("COMMIT_GATE_MODEL", "")
	t.Setenv("COMMIT_GATE_EFFORT", "")
	t.Setenv("COMMIT_GATE_RUNS", "")
	if err := os.MkdirAll(filepath.Join(home, ".steer"), 0o755); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	settings := `{"reviewer":{"effort":"medium","runs":5}}`
	if err := os.WriteFile(filepath.Join(home, ".steer", "config.json"), []byte(settings), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg := gateConfig()
	if cfg.ReviewerEffort != "high" || cfg.ReviewerRuns != 2 {
		t.Fatalf("cfg = %q/%d; want high/2", cfg.ReviewerEffort, cfg.ReviewerRuns)
	}
}

// Steer's default effort runs only beside Steer's default model, whichever of the
// settings file, the environment and the flags names the model or the effort, and
// the engine's instrument records what runs. A branch review keeps its own effort.
func TestDefaultEffortGoesWithTheDefaultModel(t *testing.T) {
	cases := []struct {
		name, file            string
		envModel, envEffort   string
		flagModel, flagEffort string
		branch                bool
		wantModel, wantEffort string
	}{
		{name: "nothing set", wantModel: "claude-sonnet-5-6", wantEffort: "low"},
		{name: "nothing set under codex", file: `{"reviewer":{"provider":"codex"}}`, wantModel: "gpt-6.1-terra", wantEffort: "low"},
		{name: "a file effort", file: `{"reviewer":{"effort":"medium"}}`, wantModel: "claude-sonnet-5-6", wantEffort: "medium"},
		{name: "an env effort", envEffort: "medium", wantModel: "claude-sonnet-5-6", wantEffort: "medium"},
		{name: "a flag effort", flagEffort: "medium", wantModel: "claude-sonnet-5-6", wantEffort: "medium"},
		{name: "a file model", file: `{"reviewer":{"model":"claude-sonnet-5-6"}}`, wantModel: "claude-sonnet-5-6"},
		{name: "an env model", envModel: "other-model", wantModel: "other-model"},
		{name: "a flag model", flagModel: "other-model", wantModel: "other-model"},
		{name: "a branch review", branch: true, wantModel: "claude-sonnet-5-6", wantEffort: "high"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oldProvider, oldModel, oldEffort := commitGateProvider, commitGateModel, commitGateEffort
			commitGateProvider, commitGateModel, commitGateEffort = "", tc.flagModel, tc.flagEffort
			t.Cleanup(func() {
				commitGateProvider, commitGateModel, commitGateEffort = oldProvider, oldModel, oldEffort
			})
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("COMMIT_GATE_MODEL", tc.envModel)
			t.Setenv("COMMIT_GATE_EFFORT", tc.envEffort)
			for _, key := range []string{settings.BranchProviderEnv, settings.BranchModelEnv, settings.BranchEffortEnv} {
				t.Setenv(key, "")
			}
			if err := os.MkdirAll(filepath.Join(home, ".steer"), 0o755); err != nil {
				t.Fatalf("create config dir: %v", err)
			}
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(home, ".steer", "config.json"), []byte(tc.file), 0o644); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}

			cfg := gateConfig()
			if tc.branch {
				var err error
				if cfg, err = settings.LoadBranch(config.BranchReviewer{}); err != nil {
					t.Fatalf("LoadBranch: %v", err)
				}
			}
			resolved, reviewer, err := settings.Resolve(cfg, nil)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			var model, effort string
			switch r := reviewer.(type) {
			case *reviewers.Codex:
				model, effort = r.Model, r.Effort
			case *reviewers.ClaudeCode:
				model, effort = r.Model, r.Effort
			}
			if model != tc.wantModel || effort != tc.wantEffort {
				t.Errorf("reviewer runs %q @ %q; want %q @ %q", model, effort, tc.wantModel, tc.wantEffort)
			}
			// The hooks hand the engine the unresolved configuration.
			for where, got := range map[string]gate.Config{"resolved": resolved, "engine": gate.NewEngine(cfg, reviewer).Config()} {
				if got.ReviewerModel != tc.wantModel || got.ReviewerEffort != tc.wantEffort {
					t.Errorf("%s config records %q @ %q; want %q @ %q",
						where, got.ReviewerModel, got.ReviewerEffort, tc.wantModel, tc.wantEffort)
				}
			}
		})
	}
}
