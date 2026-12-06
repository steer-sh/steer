package guardscope

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/codex"
	"github.com/steer-sh/steer-cli/internal/copilot"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/pi"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

// isolate points every harness at fresh directories and clears the session
// markers. Without the markers cleared the answers follow the harness the test
// itself runs under, so the suite would pass in Claude Code and fail in Codex.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	testhome.Set(t, home)
	// Project scope resolves against the working directory, so a suite run from a
	// repository carrying its own guard would read that registration.
	t.Chdir(t.TempDir())
	return home
}

func TestHookRegistrarsFollowTheInstalledHarnesses(t *testing.T) {
	home := isolate(t)

	installed, err := HookRegistrars(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(installed) != 0 {
		t.Fatalf("empty machine: got %d targets, want none", len(installed))
	}
	// The unfiltered list offers every listed harness, and Pi only once installed.
	all, err := HookRegistrars(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Harness().ID != harness.ClaudeCode || all[1].Harness().ID != harness.Codex {
		t.Fatalf("empty machine, unfiltered: got %d targets, want Claude Code and Codex", len(all))
	}

	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if installed, err = HookRegistrars(true); err != nil || len(installed) != 1 {
		t.Fatalf("claude only: got %d targets (%v)", len(installed), err)
	}

	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if installed, err = HookRegistrars(true); err != nil || len(installed) != 2 {
		t.Fatalf("both installed: got %d targets (%v)", len(installed), err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".pi", "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if installed, err = HookRegistrars(true); err != nil || len(installed) != 3 {
		t.Fatalf("all installed: got %d targets (%v)", len(installed), err)
	}

	all, err = HookRegistrars(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("all: got %d targets, want the three that register hooks", len(all))
	}
}

func TestCheckRefusesAWindowTheGuardDoesNotCover(t *testing.T) {
	isolate(t)

	// A non-guard tier is harness-independent: a check.sh or a review prompt runs
	// wherever the repository is.
	if err := Check("check", true, nil, false); err != nil {
		t.Fatalf("check tier: %v", err)
	}

	for name, scope := range map[string][]string{
		"none":       nil,
		"empty":      {""},
		"whitespace": {"  "},
		"commas":     {" , "},
	} {
		if err := Check("steer", true, scope, false); err == nil {
			t.Fatalf("scope %s: want a --scope-harness refusal", name)
		}
	}
	if err := Check("guard", false, nil, false); err == nil {
		t.Fatal("repo-only scope on a guard tier: want a refusal")
	}

	err := Check("steer", false, []string{"claude-code"}, false)
	if err == nil || !strings.Contains(err.Error(), "does not run") {
		t.Fatalf("unregistered harness: got %v", err)
	}

	// Pi supports hooks but carries no registration in this isolated home.
	err = Check("steer", false, []string{"pi"}, false)
	if err == nil || !strings.Contains(err.Error(), "does not run") {
		t.Fatalf("pi: got %v", err)
	}

	if err := Check("steer", false, []string{"claude-code"}, true); err != nil {
		t.Fatalf("--force: %v", err)
	}
	if err := Check("steer", false, []string{"nope"}, false); err == nil {
		t.Fatal("unknown harness id: want an error")
	}
}

// Codex runs no hook it has not approved, so a runner with no approval record
// guards nothing there. A present record passes: Steer cannot verify it, and
// refusing it would refuse every working install.
func TestCheckRefusesACodexRunnerWithNoApprovalRecord(t *testing.T) {
	home := isolate(t)
	if err := (codex.Registrar{}).RegisterMaster(harness.GlobalScope); err != nil {
		t.Fatalf("register master: %v", err)
	}
	if !RunnerUnapproved(harness.Codex) {
		t.Fatal("a runner with no config.toml read as approved")
	}
	err := Check("steer", false, []string{"codex"}, false)
	if err == nil || !strings.Contains(err.Error(), "no approval record") {
		t.Fatalf("unapproved runner: got %v", err)
	}
	if err := Check("steer", false, []string{"codex"}, true); err != nil {
		t.Fatalf("--force: %v", err)
	}

	hooks, err := filepath.EvalSymlinks(filepath.Join(home, ".codex", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	key := strconv.Quote(hooks + ":pre_tool_use:0:0")
	config := "[hooks.state." + key + "]\nenabled = true\n"
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Check("steer", false, []string{"codex"}, false); err != nil {
		t.Fatalf("runner with an approval record: %v", err)
	}
}

// Pi runs its guard extension only once a session loads it, and a project's only
// while Pi trusts the project, so Check refuses Pi while every registered extension
// is known not to run, and accepts it once one session loaded current bytes.
func TestCheckRefusesAPiGuardExtensionNoSessionRuns(t *testing.T) {
	home := isolate(t)
	agent := filepath.Join(home, ".pi", "agent")
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	if _, err := pi.RegisterMaster(harness.ProjectScope, "."); err != nil {
		t.Fatalf("register project extension: %v", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	project, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	trust, err := json.Marshal(map[string]bool{project: false})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agent, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "trust.json"), trust, 0o644); err != nil {
		t.Fatal(err)
	}
	err = Check("steer", false, []string{"pi"}, false)
	if err == nil || !strings.Contains(err.Error(), "no Pi session runs") {
		t.Fatalf("extension in a declined project: got %v", err)
	}
	if err := Check("steer", false, []string{"pi"}, true); err != nil {
		t.Fatalf("--force: %v", err)
	}

	if _, err := pi.RegisterMaster(harness.GlobalScope, "."); err != nil {
		t.Fatalf("register global extension: %v", err)
	}
	if !RunnerUnapproved(harness.Pi) {
		t.Fatal("a global extension no session loaded read as running")
	}
	bridge, err := pi.GuardBridgePath(harness.GlobalScope, ".")
	if err != nil {
		t.Fatal(err)
	}
	recordPiLoad(t, bridge)
	if err := Check("steer", false, []string{"pi"}, false); err != nil {
		t.Fatalf("global extension a session loaded: %v", err)
	}
}

// recordPiLoad writes the load record Pi's bridge writes when a session imports
// the current bytes at path.
func recordPiLoad(t *testing.T, path string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	record, err := json.Marshal(map[string]string{"path": resolved, "digest": hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pi.LoadDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pi.LoadDir(), "guards.json"), record, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckAcceptsARegisteredHarness(t *testing.T) {
	isolate(t)
	if err := (claude.Registrar{}).RegisterMaster(harness.GlobalScope); err != nil {
		t.Fatalf("register master: %v", err)
	}
	if err := Check("steer", false, []string{"claude-code"}, false); err != nil {
		t.Fatalf("registered harness: %v", err)
	}
	if err := Check("steer", false, []string{"claude-code", "codex"}, false); err == nil {
		t.Fatal("half-covered scope: want a refusal")
	}
}

// Copilot CLI runs a repository's Claude Code project hook and records that work as
// Copilot's, so where Copilot is installed the project hook guards it. Without
// ~/.copilot only Copilot's own global hook file does, and the advice names it.
func TestGuardedCountsCopilotByTheProjectHookWhereInstalled(t *testing.T) {
	for _, installed := range []bool{false, true} {
		home := isolate(t)
		if installed {
			if err := os.MkdirAll(filepath.Join(home, ".copilot"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(".git", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := (claude.Registrar{}).RegisterMaster(harness.ProjectScope); err != nil {
			t.Fatalf("register project master: %v", err)
		}
		guarded, err := Guarded()
		if err != nil {
			t.Fatal(err)
		}
		want := map[bool]string{false: "claude-code", true: "claude-code,copilot"}[installed]
		if got := strings.Join(idStrings(guarded), ","); got != want {
			t.Fatalf("copilot installed %v, Claude Code project hook: guarded %s, want %s", installed, got, want)
		}
		err = Check("steer", false, []string{"copilot"}, false)
		if installed && err != nil {
			t.Fatalf("copilot installed: %v, want the project hook to count", err)
		}
		if !installed && (err == nil || !strings.Contains(err.Error(), "--harness copilot --scope global`") ||
			!strings.Contains(err.Error(), "registered in: claude-code")) {
			t.Fatalf("copilot absent: got %v", err)
		}

		if err := (copilot.Registrar{}).RegisterMaster(harness.GlobalScope); err != nil {
			t.Fatalf("register copilot global master: %v", err)
		}
		if guarded, err = Guarded(); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(idStrings(guarded), ","); got != "claude-code,copilot" {
			t.Fatalf("copilot installed %v, global hook: guarded %s", installed, got)
		}
	}
}
