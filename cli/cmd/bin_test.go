package cmd

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/claude"
	codexhooks "github.com/steer-sh/steer-cli/internal/codex"
	"github.com/steer-sh/steer-cli/internal/copilot"
	"github.com/steer-sh/steer-cli/internal/steerbin"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

// TestRelinkRepointsAPATHRegistration pins the repair half: a registration
// written before the stable executable existed names the bare word, and one
// install rewrites it to the absolute path, keeping its timeout and dropping the
// reviewer flags that outrank the settings file.
func TestRelinkRepointsAPATHRegistration(t *testing.T) {
	home := t.TempDir()
	testhome.Set(t, home)
	if err := claude.RegisterCommitGateHook(claude.GlobalScope,
		"steer commit-gate review --provider gemini", 210); err != nil {
		t.Fatal(err)
	}
	path, err := steerbin.Ensure()
	if err != nil {
		t.Fatal(err)
	}

	rewritten, err := relinkClaude(quietReport(), claude.GlobalScope, path)
	if err != nil {
		t.Fatal(err)
	}
	if rewritten != 1 {
		t.Fatalf("rewrote %d registration(s), want 1", rewritten)
	}

	gate := claude.CommitGateHookArmed(claude.GlobalScope)
	want := steerbin.Quote(path) + " commit-gate review"
	if gate.Command != want {
		t.Fatalf("gate command = %q, want %q", gate.Command, want)
	}
	if gate.Timeout != 210 {
		t.Fatalf("timeout = %d, want 210 preserved", gate.Timeout)
	}
	if steerbin.Resolve(gate.Command) != steerbin.Resolvable {
		t.Fatal("the rewritten command does not resolve")
	}

	// A second install rewrites nothing: the registrations already name the path.
	rewritten, err = relinkClaude(quietReport(), claude.GlobalScope, path)
	if err != nil {
		t.Fatal(err)
	}
	if rewritten != 0 {
		t.Fatalf("second pass rewrote %d registration(s), want 0", rewritten)
	}
}

// TestAForeignCommandIsNeverRewritten: a user's own wrapper script keeps the
// registration it was given. Steer repoints its own command, not everyone's.
func TestAForeignCommandIsNeverRewritten(t *testing.T) {
	home := t.TempDir()
	testhome.Set(t, home)
	wrapper := "/usr/local/bin/my-wrapper commit-gate review"
	if err := claude.RegisterCommitGateHook(claude.GlobalScope, wrapper, 210); err != nil {
		t.Fatal(err)
	}
	path, err := steerbin.Ensure()
	if err != nil {
		t.Fatal(err)
	}

	rewritten, err := relinkClaude(quietReport(), claude.GlobalScope, path)
	if err != nil {
		t.Fatal(err)
	}

	if rewritten != 0 {
		t.Fatalf("rewrote %d registration(s), want 0", rewritten)
	}
	if got := claude.CommitGateHookArmed(claude.GlobalScope).Command; got != wrapper {
		t.Fatalf("command = %q, want %q", got, wrapper)
	}
}

// TestInstallRegistersTheStableExecutable pins the install half: the command a
// fresh registration carries names the absolute path, not the bare word.
func TestInstallRegistersTheStableExecutable(t *testing.T) {
	home := t.TempDir()
	testhome.Set(t, home)
	path, err := steerbin.Ensure()
	if err != nil {
		t.Fatal(err)
	}

	command := steerHookCommand("commit-gate review")

	if !strings.HasPrefix(command, steerbin.Quote(path)) {
		t.Fatalf("command = %q, want it to name %q", command, path)
	}
	if steerbin.Resolve(command) != steerbin.Resolvable {
		t.Fatal("a fresh registration names a command that does not resolve")
	}
}

// TestRelinkAddsSubagentStopToAStopOnlyResolver pins that an install whose resolver
// predates the subagent ledger backstop gains it on SubagentStop, and that no rewrite
// copies a user's wrapper onto SubagentStop or strips one already there.
func TestRelinkAddsSubagentStopToAStopOnlyResolver(t *testing.T) {
	steer := func(path string) string {
		return steerbin.Quote(path) + " commit-gate backfill --if-due --apply --quiet"
	}
	const wrapper = "/usr/local/bin/my-wrapper commit-gate backfill"
	for _, tc := range []struct {
		name     string
		command  func(path string) string
		sub      string
		repaired bool
	}{
		{"steer's resolver", steer, "", true},
		{"a user's wrapper", func(string) string { return wrapper }, "", false},
		{"steer's resolver beside a user's limited wrapper", steer, wrapper, false},
		{"an old-path resolver beside a user's limited wrapper", func(string) string {
			return "steer commit-gate backfill --if-due --apply --quiet"
		}, wrapper, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testhome.Set(t, t.TempDir())
			path, err := steerbin.Ensure()
			if err != nil {
				t.Fatal(err)
			}
			hooks := map[string]any{"Stop": []any{map[string]any{"hooks": []any{
				map[string]any{"type": "command", "command": tc.command(path), "timeout": 30}}}}}
			if tc.sub != "" {
				hooks["SubagentStop"] = []any{map[string]any{"matcher": "Explore", "hooks": []any{
					map[string]any{"type": "command", "command": tc.sub}}}}
			}
			file, err := claude.GetSettingsFile(claude.GlobalScope)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(map[string]any{"hooks": hooks})
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, data, 0o644); err != nil {
				t.Fatal(err)
			}
			rewritten, err := relinkClaude(quietReport(), claude.GlobalScope, path)
			if err != nil {
				t.Fatal(err)
			}
			a := claude.BackfillHookArming(claude.GlobalScope)
			if tc.sub != "" && !slices.Contains(a.Commands, tc.sub) {
				t.Fatalf("the user's SubagentStop wrapper was removed: %+v", a)
			}
			if a.Complete != tc.repaired || (rewritten == 1) != tc.repaired || a.Command != tc.command(path) || a.Timeout != 30 {
				t.Fatalf("rewritten %d, arming %+v; want complete %v with the command and timeout kept",
					rewritten, a, tc.repaired)
			}
		})
	}
}

// TestCodexRelinkWritesNoEmptyResolver pins that repointing a Codex gate whose
// resolver is not registered leaves the turn-end events alone. The writer arms
// both channels in one save, and an empty resolver command means "arm the gate
// only" — not "register a hook that runs nothing".
func TestCodexRelinkWritesNoEmptyResolver(t *testing.T) {
	home := t.TempDir()
	testhome.Set(t, home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	cwd := withCmdProjectTempDir(t)
	_ = cwd
	if _, err := codexhooks.RegisterCommitGate(claude.GlobalScope, cwd,
		"steer commit-gate review-codex", 210); err != nil {
		t.Fatal(err)
	}
	path, err := steerbin.Ensure()
	if err != nil {
		t.Fatal(err)
	}

	rewritten, err := relinkCodex(quietReport(), claude.GlobalScope, path)
	if err != nil {
		t.Fatal(err)
	}

	if rewritten != 1 {
		t.Fatalf("rewrote %d registration(s), want 1 (the gate alone)", rewritten)
	}
	gate := codexhooks.CommitGateArming(claude.GlobalScope, cwd)
	if !strings.HasPrefix(gate.Command, steerbin.Quote(path)) {
		t.Fatalf("gate command = %q, want the stable path", gate.Command)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".codex", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"Stop"`) || strings.Contains(string(raw), `"SubagentStop"`) {
		t.Fatalf("a resolver event was written with no resolver registered:\n%s", raw)
	}
}

// TestRelinkRepointsABareGuardMaster: an install repairs a project registration that
// a session's cd would break, and a second install changes nothing.
func TestRelinkRepointsABareGuardMaster(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Chdir(t.TempDir())
	if err := claude.RegisterMasterHook(claude.ProjectScope); err != nil {
		t.Fatal(err)
	}
	settings, err := claude.LoadSettings(claude.ProjectScope)
	if err != nil {
		t.Fatal(err)
	}
	settings.Hooks.PreToolUse[0].Hooks[0].Command = "python3 .steer/hooks/" + claude.MasterHookName
	if err := claude.SaveSettings(claude.ProjectScope, settings); err != nil {
		t.Fatal(err)
	}

	path, err := steerbin.Ensure()
	if err != nil {
		t.Fatal(err)
	}
	rewritten, err := relinkClaude(quietReport(), claude.ProjectScope, path)
	if err != nil {
		t.Fatal(err)
	}
	if rewritten != 1 {
		t.Fatalf("rewrote %d registration(s), want 1", rewritten)
	}
	want, err := claude.GetMasterHookCommand(claude.ProjectScope)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := (claude.Registrar{}).RegisteredMasterCommand(claude.ProjectScope); got != want {
		t.Fatalf("command = %q, want %q", got, want)
	}
	if rewritten, err = relinkClaude(quietReport(), claude.ProjectScope, path); err != nil || rewritten != 0 {
		t.Fatalf("second pass rewrote %d, %v; want 0", rewritten, err)
	}
}

// TestRelinkRepointsABareCodexGuardMaster: an install repairs a Codex project
// registration that a session started in a subdirectory would break, and a second
// install changes nothing.
func TestRelinkRepointsABareCodexGuardMaster(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(".codex", 0o755); err != nil {
		t.Fatal(err)
	}
	bare := `{"hooks":{"PreToolUse":[{"matcher":"Bash|apply_patch","hooks":[{"type":"command",` +
		`"command":"python3 .steer/hooks/steer-hooks.py --harness codex"}]}]}}`
	if err := os.WriteFile(filepath.Join(".codex", "hooks.json"), []byte(bare), 0o644); err != nil {
		t.Fatal(err)
	}

	rewritten, err := relinkCodexMaster(quietReport(), claude.ProjectScope)
	if err != nil || rewritten != 1 {
		t.Fatalf("rewrote %d, %v; want 1", rewritten, err)
	}
	want, err := codexhooks.MasterCommand(claude.ProjectScope, ".")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := (codexhooks.Registrar{}).RegisteredMasterCommand(claude.ProjectScope); got != want {
		t.Fatalf("command = %q, want %q", got, want)
	}
	if rewritten, err = relinkCodexMaster(quietReport(), claude.ProjectScope); err != nil || rewritten != 0 {
		t.Fatalf("second pass rewrote %d, %v; want 0", rewritten, err)
	}
}

// TestRecordPluginCopiesNamesEveryInstalledPlugin: a plugin the stable executable was
// not copied from is recorded while its harness names it, so its removal is named later.
func TestRecordPluginCopiesNamesEveryInstalledPlugin(t *testing.T) {
	home := t.TempDir()
	testhome.Set(t, home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	root := filepath.Join(home, ".codex", "plugins", "cache", "m", "steer", "0.1.7")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".steer", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	recordPluginCopies()
	if got := steerbin.Sources(); len(got) != 0 {
		t.Fatalf("a cache directory Codex no longer names was recorded: %q", got)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("[plugins.\"steer@m\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recordPluginCopies()
	got := steerbin.Sources()
	if len(got) != 1 || got[0] != root {
		t.Fatalf("Sources() = %q, want the Codex plugin copy %q", got, root)
	}
}

// quietReport is an install report that prints nothing.
func quietReport() *installReport { return &installReport{out: io.Discard} }

// Copilot CLI's global gate and Stop runner, each written with the bare word, are
// repointed to the stable executable with their timeouts kept, then each counts as
// a global registration that calls it, and uninstall names each file and deletes it.
func TestCopilotGlobalFilesAreRelinkedThenUninstalled(t *testing.T) {
	for _, c := range []struct {
		channel  string
		args     string
		register func(scope, command string, timeout int) (string, error)
		arming   func(scope string) copilot.Arming
	}{
		{"commit gate", copilot.GateArgs, copilot.RegisterCommitGate, copilot.CommitGateArming},
		{"check runner", copilot.RunnerArgs, copilot.RegisterCheckRunner, copilot.CheckRunnerArming},
	} {
		t.Run(c.channel, func(t *testing.T) {
			testhome.Set(t, t.TempDir())
			t.Setenv("COPILOT_HOME", "")
			if _, err := c.register(claude.GlobalScope, "steer "+c.args, 460); err != nil {
				t.Fatal(err)
			}
			path, err := steerbin.Ensure()
			if err != nil {
				t.Fatal(err)
			}
			if stableRegistered(path) {
				t.Fatal("a bare-word registration reads as calling the stable executable")
			}
			if rewritten, err := relinkCopilot(quietReport(), claude.GlobalScope, path); err != nil || rewritten != 1 {
				t.Fatalf("relink rewrote %d, %v; want 1", rewritten, err)
			}
			arming := c.arming(claude.GlobalScope)
			if want := steerbin.Quote(path) + " " + c.args; arming.Command != want || arming.Timeout != 460 || !arming.Effective() {
				t.Fatalf("%s = %+v, want %q with timeout 460", c.channel, arming, want)
			}
			if !stableRegistered(path) {
				t.Fatalf("a Copilot-only %s does not count as a global registration, so SessionStart never refreshes the binary", c.channel)
			}

			items, err := uninstallItems(claude.GlobalScope)
			if err != nil {
				t.Fatal(err)
			}
			var removed bool
			for _, item := range items {
				if item.What == "Copilot CLI, global scope: "+c.channel && item.Path == arming.Path {
					if err := item.Remove(); err != nil {
						t.Fatal(err)
					}
					removed = true
				}
			}
			if _, err := os.Stat(arming.Path); !removed || !os.IsNotExist(err) {
				t.Fatalf("uninstall named the %s file: %v; file after removal: %v", c.channel, removed, err)
			}
		})
	}
}
