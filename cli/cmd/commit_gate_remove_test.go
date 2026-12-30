package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/checks"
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

// The commit gate and the Stop runner arm Copilot CLI in their own global files,
// and at project scope arm the Claude Code registration Copilot runs, never a
// second one.
func TestChannelHarnessForEachScope(t *testing.T) {
	for channel, parse := range map[string]func(string, string) (harness.ID, error){
		"commit gate": gateHarness, "check runner": runnerHarness,
	} {
		for _, c := range []struct {
			name, scope string
			want        harness.ID
		}{
			{"copilot", harness.GlobalScope, harness.Copilot},
			{"copilot", harness.ProjectScope, harness.ClaudeCode},
			{"codex", harness.ProjectScope, harness.Codex},
		} {
			if id, err := parse(c.name, c.scope); err != nil || id != c.want {
				t.Errorf("%s harness(%s, %s) = %v, %v; want %v", channel, c.name, c.scope, id, err, c.want)
			}
		}
	}
}

// Copilot CLI's global gate and Stop runner each answer nothing in a repository
// whose Claude Code project registration of the same channel would run, and act
// everywhere else: under another matcher, naming another machine's executable, of
// another hook type, async, running another subcommand, only naming the channel's
// words, or without a timeout as long as a review or a run, the project hook does
// not do the channel's work, and in a repository Copilot's saved trustedFolders
// does not name, Copilot runs no project hook.
func TestCopilotGlobalChannelsStandAsideForTheProjectChannel(t *testing.T) {
	testhome.Set(t, t.TempDir())
	stable, err := steerbin.Ensure()
	if err != nil {
		t.Fatal(err)
	}
	quoted := steerbin.Quote(stable)
	review := gateConfig().HookTimeout()
	for _, c := range []struct {
		channel, event, matcher, args, otherArgs string
		timeout                                  int
		register                                 func(command string, timeout int) error
		runs                                     func([]byte) bool
	}{
		{"commit gate", "PreToolUse", "Bash", "commit-gate review", "commit-gate review-codex", review,
			func(command string, timeout int) error {
				return claude.RegisterCommitGateHook(claude.ProjectScope, command, timeout)
			},
			func(payload []byte) bool { return projectGateRuns(payload, review) }},
		{"check runner", "Stop", "", "check hook --harness claude-code", "check hook --harness codex",
			checks.RegisteredHookTimeout(),
			func(command string, timeout int) error {
				return claude.RegisterCheckHook(claude.ProjectScope, command, timeout)
			},
			projectRunnerRuns},
	} {
		t.Run(c.channel, func(t *testing.T) {
			entry := func(matcher, kind, command string, fields ...string) string {
				hook := `"hooks":[{"type":"` + kind + `","command":"` + command + `"` + strings.Join(fields, "") + `}]`
				if matcher == "" {
					return `{` + hook + `}`
				}
				return `{"matcher":"` + matcher + `",` + hook + `}`
			}
			entries := map[string]string{
				"another type":       entry(c.matcher, "prompt", stable+" "+c.args),
				"another subcommand": entry(c.matcher, "command", stable+" "+c.otherArgs),
				"elsewhere":          entry(c.matcher, "command", "/nonexistent/.steer/bin/steer "+c.args),
				"foreign":            entry(c.matcher, "command", "echo "+c.args),
				"another matcher":    entry("Edit", "command", stable+" "+c.args),
				"async":              entry(c.matcher, "command", stable+" "+c.args, `,"async":true`),
				"short timeout":      entry(c.matcher, "command", stable+" "+c.args, `,"timeout":`+strconv.Itoa(c.timeout-1)),
				"no timeout":         entry(c.matcher, "command", stable+" "+c.args),
				"untrusted":          entry(c.matcher, "command", stable+" "+c.args, `,"timeout":`+strconv.Itoa(c.timeout)),
			}
			want := map[string]bool{"armed": true, "bare": false}
			repos := map[string]string{}
			for name := range want {
				repos[name] = t.TempDir()
			}
			for name := range entries {
				repos[name], want[name] = t.TempDir(), false
			}
			for _, repo := range repos {
				if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
					t.Fatalf("git init: %v\n%s", err, out)
				}
			}
			var trusted []string
			for name, repo := range repos {
				if name != "untrusted" {
					trusted = append(trusted, repo)
				}
			}
			list, _ := json.Marshal(trusted)
			config := "// User settings belong in settings.json.\n{\"marketplace\": \"https://example.com/a\", /* saved */ \"trustedFolders\": " + string(list) + "}\n"
			if err := os.MkdirAll(filepath.Join(os.Getenv("HOME"), ".copilot"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".copilot", "config.json"), []byte(config), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Chdir(repos["armed"])
			if err := c.register(quoted+" "+c.args, c.timeout); err != nil {
				t.Fatal(err)
			}
			for name, e := range entries {
				if err := os.MkdirAll(filepath.Join(repos[name], ".claude"), 0o755); err != nil {
					t.Fatal(err)
				}
				settings := `{"hooks":{"` + c.event + `":[` + e + `]}}`
				if err := os.WriteFile(filepath.Join(repos[name], ".claude", "settings.json"), []byte(settings), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for name, w := range want {
				payload, _ := json.Marshal(map[string]string{"cwd": repos[name], "hook_event_name": c.event})
				if got := c.runs(payload); got != w {
					t.Errorf("%s: project %s runs = %v, want %v", name, c.channel, got, w)
				}
			}
		})
	}
}
