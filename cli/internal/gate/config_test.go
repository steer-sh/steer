package gate

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	steerconfig "github.com/steer-sh/steer-cli/internal/config"
	"github.com/steer-sh/steer-cli/internal/steerpath"
)

func tempConfigHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}
	for _, key := range []string{
		"COMMIT_GATE_STATE_DIR", "COMMIT_GATE_RUNS",
		"COMMIT_GATE_TIMEOUT", "COMMIT_GATE_MAX_FIRINGS", "COMMIT_GATE_MODEL",
		"COMMIT_GATE_EFFORT", "COMMIT_GATE_FINAL_REVIEW",
	} {
		t.Setenv(key, "")
	}
}

func TestLoadAppliesFileBetweenDefaultsAndEnvironment(t *testing.T) {
	tempConfigHome(t)
	if err := steerconfig.Save(steerconfig.Config{Reviewer: steerconfig.Reviewer{
		Provider: "codex",
		Model:    "file-model",
		Effort:   "medium",
		Runs:     5,
		Timeout:  210,
	}}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	t.Setenv("COMMIT_GATE_MODEL", "env-model")
	t.Setenv("COMMIT_GATE_EFFORT", "high")
	t.Setenv("COMMIT_GATE_RUNS", "7")
	t.Setenv("COMMIT_GATE_TIMEOUT", "240")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ReviewerProvider != "codex" {
		t.Errorf("ReviewerProvider = %q; want codex", cfg.ReviewerProvider)
	}
	if cfg.ReviewerModelOverride != "env-model" {
		t.Errorf("ReviewerModelOverride = %q; want env-model", cfg.ReviewerModelOverride)
	}
	if cfg.ReviewerEffort != "high" {
		t.Errorf("ReviewerEffort = %q; want high", cfg.ReviewerEffort)
	}
	if cfg.ReviewerRuns != 7 {
		t.Errorf("ReviewerRuns = %d; want 7", cfg.ReviewerRuns)
	}
	if cfg.ReviewTimeout != 240*time.Second {
		t.Errorf("ReviewTimeout = %s; want 4m0s", cfg.ReviewTimeout)
	}
}

func TestLoadMissingFileKeepsShippedDefaults(t *testing.T) {
	tempConfigHome(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ReviewerProvider != "claude-code" || cfg.ReviewerModel != "claude-sonnet-5-6" {
		t.Fatalf("reviewer defaults = %q/%q; want claude-code/claude-sonnet-5-6",
			cfg.ReviewerProvider, cfg.ReviewerModel)
	}
	if cfg.ReviewerEffort != "" {
		t.Fatalf("ReviewerEffort = %q; want the provider's own", cfg.ReviewerEffort)
	}
	if cfg.ReviewerRuns != defaultReviewerRuns || cfg.ReviewTimeout != defaultReviewTimeout {
		t.Fatalf("panel defaults = %d/%s; want %d/%s",
			cfg.ReviewerRuns, cfg.ReviewTimeout, defaultReviewerRuns, defaultReviewTimeout)
	}
}

func TestLoadReportsAMalformedSettingsFile(t *testing.T) {
	tempConfigHome(t)
	path := steerpath.ConfigFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("COMMIT_GATE_RUNS", "9")

	cfg, err := Load()
	if err == nil {
		t.Fatal("Load returned no error over a malformed settings file")
	}
	// The gate still has to answer, and the environment still outranks the file.
	if cfg.ReviewerProvider != "claude-code" || cfg.ReviewerRuns != 9 {
		t.Fatalf("cfg = %s/%d; want claude-code/9", cfg.ReviewerProvider, cfg.ReviewerRuns)
	}
}

// TestLoadReadsTheBlockLimit: the file's reviewer.rounds sets MaxFirings, the
// environment outranks it, and a value above MaxFiringsLimit runs as the limit.
func TestLoadReadsTheBlockLimit(t *testing.T) {
	tempConfigHome(t)
	save := func(rounds int) {
		t.Helper()
		if err := steerconfig.Save(steerconfig.Config{Reviewer: steerconfig.Reviewer{Rounds: rounds}}); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
	load := func() int {
		t.Helper()
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return cfg.MaxFirings
	}
	if got := load(); got != defaultMaxFirings {
		t.Errorf("unset MaxFirings = %d, want %d", got, defaultMaxFirings)
	}
	save(2)
	if got := load(); got != 2 {
		t.Errorf("file MaxFirings = %d, want 2", got)
	}
	save(MaxFiringsLimit + 5)
	if got := load(); got != MaxFiringsLimit {
		t.Errorf("file MaxFirings above the limit = %d, want %d", got, MaxFiringsLimit)
	}
	save(2)
	t.Setenv("COMMIT_GATE_MAX_FIRINGS", "6")
	if got := load(); got != 6 {
		t.Errorf("environment MaxFirings = %d, want 6", got)
	}
	t.Setenv("COMMIT_GATE_MAX_FIRINGS", "99")
	if got := load(); got != MaxFiringsLimit {
		t.Errorf("environment MaxFirings above the limit = %d, want %d", got, MaxFiringsLimit)
	}
}

// TestLoadReadsTheFinalReviewSetting: reviewer.final_review is off when unset, the file
// turns it on, and the environment outranks the file with on or off alone.
func TestLoadReadsTheFinalReviewSetting(t *testing.T) {
	tempConfigHome(t)
	load := func() bool {
		t.Helper()
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return cfg.FinalReview
	}
	if load() {
		t.Error("unset reads as on")
	}
	if err := steerconfig.Save(steerconfig.Config{Reviewer: steerconfig.Reviewer{FinalReview: "on"}}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	for env, want := range map[string]bool{"": true, "off": false, "no": true} {
		t.Setenv("COMMIT_GATE_FINAL_REVIEW", env)
		if got := load(); got != want {
			t.Errorf("file on, environment %q: %v, want %v", env, got, want)
		}
	}
}
