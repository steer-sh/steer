package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/steerbin"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

// TestCommitGateRemoveNeedsATarget: a removal with a flag missing changes nothing.
func TestCommitGateRemoveNeedsATarget(t *testing.T) {
	dir := t.TempDir()
	testhome.Set(t, dir)
	t.Chdir(dir)
	settings := filepath.Join(dir, ".claude", "settings.json")
	if err := claude.RegisterCommitGateAndResolver(claude.GlobalScope, "steer commit-gate review", 460, "steer commit-gate backfill --if-due --apply --quiet", 30); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	cmd := commitGateRemoveCmd
	commitGateRemoveHarness = "claude-code"
	t.Cleanup(func() { commitGateRemoveHarness = "" })
	err = cmd.RunE(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "--scope") || !strings.Contains(err.Error(), "claude-code global") {
		t.Fatalf("err = %v, want a refusal naming --scope and the registered gate", err)
	}
	after, _ := os.ReadFile(settings)
	if string(before) != string(after) {
		t.Error("a refused removal rewrote the settings file")
	}
}

// TestCommitGateRemoveResultSaysNothingChanged: "Removed" prints only for a removal.
func TestCommitGateRemoveResultSaysNothingChanged(t *testing.T) {
	if got := commitGateRemoveResult("Codex", "project", "/p", false); strings.Contains(got, "Removed") || !strings.Contains(got, "nothing changed") {
		t.Errorf("no-op result = %q", got)
	}
	if got := commitGateRemoveResult("Codex", "project", "/p", true); !strings.Contains(got, "Removed Codex commit review hooks from /p") {
		t.Errorf("removal result = %q", got)
	}
}

// TestRemoveFlagLeavesInstallDefault: the two commands keep separate harness values.
func TestRemoveFlagLeavesInstallDefault(t *testing.T) {
	if commitGateHarness != "claude-code" {
		t.Errorf("install's default harness = %q", commitGateHarness)
	}
}

// The Stop runner refuses a harness it cannot arm, rather than writing another
// harness's registration under its name.
func TestChannelsRefuseAHarnessTheyCannotArm(t *testing.T) {
	if _, err := blockingHarness("copilot"); err == nil || !strings.Contains(err.Error(), "not copilot") {
		t.Errorf("check runner accepted copilot: %v", err)
	}
	if id, err := blockingHarness("codex"); err != nil || id != harness.Codex {
		t.Errorf("check runner refused codex: %v, %v", id, err)
	}
}

// The commit gate arms Copilot CLI in its own global file, and at project scope
// arms the Claude Code registration Copilot runs, never a second one.
func TestCommitGateHarnessForEachScope(t *testing.T) {
	for _, c := range []struct {
		name, scope string
		want        harness.ID
	}{
		{"copilot", harness.GlobalScope, harness.Copilot},
		{"copilot", harness.ProjectScope, harness.ClaudeCode},
		{"codex", harness.ProjectScope, harness.Codex},
	} {
		if id, err := gateHarness(c.name, c.scope); err != nil || id != c.want {
			t.Errorf("gateHarness(%s, %s) = %v, %v; want %v", c.name, c.scope, id, err, c.want)
		}
	}
}

// Copilot CLI's global gate answers nothing in a repository whose Claude Code
// project gate is registered, which Copilot runs for the same call, and reviews
// everywhere else.
func TestCopilotGlobalGateStandsAsideForTheProjectGate(t *testing.T) {
	testhome.Set(t, t.TempDir())
	armed, bare, inert, elsewhere, foreign := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	for _, repo := range []string{armed, bare, inert, elsewhere, foreign} {
		if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
	}
	stable, err := steerbin.Ensure()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(armed)
	if err := claude.RegisterCommitGateHook(claude.ProjectScope, steerbin.Quote(stable)+" commit-gate review", 460); err != nil {
		t.Fatal(err)
	}
	// A gate under another matcher never runs on a commit, one naming another
	// machine's executable cannot start, and a command that only names the review
	// is not steer's, so none of them reviews it.
	for repo, entry := range map[string]string{
		inert:     `{"matcher":"Edit","hooks":[{"type":"command","command":"` + stable + ` commit-gate review"}]}`,
		elsewhere: `{"matcher":"Bash","hooks":[{"type":"command","command":"/nonexistent/.steer/bin/steer commit-gate review"}]}`,
		foreign:   `{"matcher":"Bash","hooks":[{"type":"command","command":"echo commit-gate review"}]}`,
	} {
		if err := os.MkdirAll(filepath.Join(repo, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		settings := `{"hooks":{"PreToolUse":[` + entry + `]}}`
		if err := os.WriteFile(filepath.Join(repo, ".claude", "settings.json"), []byte(settings), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for repo, want := range map[string]bool{armed: true, bare: false, inert: false, elsewhere: false, foreign: false} {
		payload, _ := json.Marshal(map[string]string{"cwd": repo, "tool_name": "Bash"})
		if got := projectGateRuns(payload); got != want {
			t.Errorf("projectGateRuns in %s = %v, want %v", repo, got, want)
		}
	}
}
