package status

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/codex"
	"github.com/steer-sh/steer-cli/internal/guard"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

// projectDir moves into an empty repository root, so a scope read sees only what
// the test writes.
func projectDir(t *testing.T) string {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to read the working directory: %v", err)
	}
	dir := t.TempDir()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("failed to enter the temp directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	return dir
}

// registerMaster writes a settings.json invoking master at path.
func registerMaster(t *testing.T, root, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatalf("failed to create .claude: %v", err)
	}
	settings := []byte(`{"hooks":{"PreToolUse":[{"matcher":"Edit","hooks":[{"type":"command","command":"python3 ` +
		filepath.ToSlash(path) + `"}]}]}}`)
	if err := os.WriteFile(filepath.Join(root, ".claude", "settings.json"), settings, 0o644); err != nil {
		t.Fatalf("failed to write settings.json: %v", err)
	}
}

// TestMasterRuntimeReadsTheRegisteredFile pins the split a migrated machine
// creates: two masters on disk, and the state has to describe the one the
// harness actually invokes.
func TestMasterRuntimeReadsTheRegisteredFile(t *testing.T) {
	root := projectDir(t)

	stale := filepath.Join(root, "legacy", claude.MasterHookName)
	fresh := filepath.Join(root, "neutral", claude.MasterHookName)
	for path, line := range map[string]string{
		stale: guard.StampPrefix + `{"runtime":"deadbeef","version":"0.0.1"}` + "\n",
		fresh: guard.StampLine("9.9.9"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("failed to create %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte("#!/usr/bin/env python3\n"+line), 0o755); err != nil {
			t.Fatalf("failed to write %s: %v", path, err)
		}
	}

	registerMaster(t, root, stale)
	rows := MasterRuntimes(claude.ProjectScope)
	row := rowFor(t, rows, "claude-code")
	if row.State != MasterStale {
		t.Fatalf("state: got %q, want %q", row.State, MasterStale)
	}
	if !row.Stale() {
		t.Error("a stale master does not report as stale")
	}
	if row.Runtime != "deadbeef" || row.Expected != guard.RuntimeDigest() {
		t.Errorf("runtime %q, expected %q", row.Runtime, row.Expected)
	}
	if MasterPhrase(nil, row) == "" {
		t.Error("a stale master renders no phrase")
	}

	registerMaster(t, root, fresh)
	row = rowFor(t, MasterRuntimes(claude.ProjectScope), "claude-code")
	if row.State != MasterCurrent {
		t.Fatalf("state after registering the rebuilt master: got %q, want %q", row.State, MasterCurrent)
	}
	if row.Stale() {
		t.Error("a current master reports as stale")
	}
}

// TestAnUnstampedMasterIsUnknown pins that absence never reads as current: every
// store built before the stamp existed is unstamped, and those are exactly the
// machines that need the rebuild.
func TestAnUnstampedMasterIsUnknown(t *testing.T) {
	root := projectDir(t)
	master := filepath.Join(root, "hooks", claude.MasterHookName)
	if err := os.MkdirAll(filepath.Dir(master), 0o755); err != nil {
		t.Fatalf("failed to create the store: %v", err)
	}
	if err := os.WriteFile(master, []byte("#!/usr/bin/env python3\nimport os\n"), 0o755); err != nil {
		t.Fatalf("failed to write the master: %v", err)
	}
	registerMaster(t, root, master)

	row := rowFor(t, MasterRuntimes(claude.ProjectScope), "claude-code")
	if row.State != MasterUnknown {
		t.Fatalf("state: got %q, want %q", row.State, MasterUnknown)
	}
	if !row.Stale() {
		t.Error("an unstamped master does not report as needing a rebuild")
	}
}

// TestAnUnregisteredHarnessReportsNoMaster keeps a harness that was never
// installed into out of the stale count.
func TestAnUnregisteredHarnessReportsNoMaster(t *testing.T) {
	projectDir(t)
	row := rowFor(t, MasterRuntimes(claude.ProjectScope), "codex")
	if row.State != MasterNotRegistered {
		t.Fatalf("state: got %q, want %q", row.State, MasterNotRegistered)
	}
	if row.Stale() {
		t.Error("an unregistered harness reports as stale")
	}
	if MasterPhrase(nil, row) != "" {
		t.Error("an unregistered harness renders a phrase")
	}
}

// TestACopilotOnlyProjectReadsOneRunner pins Copilot CLI's project row on a
// machine without Claude Code: it stands for the shared .claude/settings.json
// only while that file registers no master, so arming is offered once, and a
// registered project reads one runner, Claude Code's, never two for one hook.
// That runner reads detached when the file names a master outside the store, and
// Copilot CLI is the repair's target for it; an unregistered store stays unarmed.
func TestACopilotOnlyProjectReadsOneRunner(t *testing.T) {
	root := projectDir(t)
	home := t.TempDir()
	testhome.Set(t, home)
	t.Setenv("COPILOT_AGENT_SESSION_ID", "")
	t.Setenv("CODEX_HOME", filepath.Join(home, "no-codex"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "no-pi"))
	if err := os.MkdirAll(filepath.Join(home, ".copilot"), 0o755); err != nil {
		t.Fatal(err)
	}

	runners := func() []string {
		var ids []string
		for _, row := range MasterRuntimes(claude.ProjectScope) {
			if row.Harness == "claude-code" || row.Harness == "copilot" {
				ids = append(ids, row.Harness)
			}
		}
		return ids
	}
	if got := runners(); !slices.Equal(got, []string{"claude-code", "copilot"}) {
		t.Fatalf("unregistered project runners = %v, want Claude Code and Copilot CLI", got)
	}
	if row := rowFor(t, MasterRuntimes(claude.ProjectScope), "copilot"); !row.Installed {
		t.Fatalf("the Copilot row offers no arming: %#v", row)
	}

	registerMaster(t, root, filepath.Join(root, ".steer", "hooks", claude.MasterHookName))
	if got := runners(); !slices.Equal(got, []string{"claude-code"}) {
		t.Fatalf("registered project runners = %v, want Claude Code's alone", got)
	}

	if _, err := claude.InstallManagedHook(claude.ProjectScope, claude.InstallManagedHookInput{
		HookName: "no-bare-python", Rule: "use python3 instead",
		Content:  []byte("#!/usr/bin/env python3\nimport sys\n\ndef main():\n    sys.exit(0)\n\nif __name__ == '__main__':\n    main()\n"),
		Metadata: claude.HookInstallMetadata{Source: claude.SourceGenerated},
	}, claude.Registrar{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	rows := MasterRuntimes(claude.ProjectScope)
	if row := rowFor(t, rows, "claude-code"); row.Detached() {
		t.Fatalf("an unregistered store under Copilot CLI alone reads Claude Code detached: %#v", row)
	}
	if row := rowFor(t, rows, "copilot"); !row.Unarmed() {
		t.Fatalf("an unregistered store under Copilot CLI alone = %#v, want an unarmed Copilot row", row)
	}

	registerMaster(t, root, filepath.Join(root, "elsewhere", claude.MasterHookName))
	if err := os.MkdirAll(filepath.Join(home, "pi"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "pi"))
	rows = MasterRuntimes(claude.ProjectScope)
	if row := rowFor(t, rows, "claude-code"); !row.Detached() {
		t.Fatalf("a shared registration outside the store under Copilot CLI alone = %#v, want detached", row)
	}
	if got := RepairTargets(nil, rows, claude.ProjectScope); !slices.Contains(got, "copilot") {
		t.Fatalf("repair targets = %v, want Copilot CLI, the installed agent that writes the shared file", got)
	}
}

// A Codex runner with no approval record is registered and runs no guard; the
// row says so, while Claude Code, which reviews no hook trust, reads not-applicable.
func TestACodexRunnerWithNoApprovalRecordReadsUnapproved(t *testing.T) {
	projectDir(t)
	t.Setenv("CODEX_HOME", t.TempDir())
	if err := (codex.Registrar{}).RegisterMaster(claude.ProjectScope); err != nil {
		t.Fatalf("register master: %v", err)
	}
	row := rowFor(t, MasterRuntimes(claude.ProjectScope), "codex")
	if row.State == MasterNotRegistered || row.Trust != TrustMissing || !row.RunnerUnapproved() {
		t.Fatalf("codex row = %#v", row)
	}
	if !strings.Contains(RunnerTrustPhrase(row), "/hooks") {
		t.Errorf("phrase = %q", RunnerTrustPhrase(row))
	}
	if other := rowFor(t, MasterRuntimes(claude.ProjectScope), "claude-code"); other.RunnerUnapproved() {
		t.Errorf("an unregistered Claude Code row reads unapproved: %#v", other)
	}
}

// A rule written while only Claude Code was installed reads as missing from the
// Codex document, and a harness that is not installed gets no row at all.
func TestRulesPresenceCoversInstalledHarnessesOnly(t *testing.T) {
	root := projectDir(t)
	testhome.Set(t, root)
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(root, "no-pi"))

	if _, err := claude.InstallManagedRule(claude.ProjectScope, "config-path",
		"resolve a config path from the repo root", claude.Registrar{}); err != nil {
		t.Fatal(err)
	}

	rows := RulesPresences(claude.ProjectScope, guardRegistrars())
	if len(rows) != 2 {
		t.Fatalf("rows = %#v, want Claude Code and Codex only", rows)
	}
	for _, row := range rows {
		switch row.Harness {
		case "claude-code":
			if row.State != RulesCurrent || row.Expected != 1 {
				t.Errorf("claude-code row = %#v", row)
			}
		case "codex":
			if row.State != RulesDrifted || len(row.Missing) != 1 || row.Missing[0] != "config-path" || !row.NeedsSync() {
				t.Errorf("codex row = %#v", row)
			}
		default:
			t.Errorf("unexpected row for %s", row.Harness)
		}
	}
}

// An installed Pi whose document carries no Steer rule gets no rules row, so an
// optional harness is never named for drift Steer did not cause. Once the shared
// project AGENTS.md carries the section, the Pi row reads it.
func TestAnUnlistedHarnessReadsRulesOnlyWhereSteerWroteThem(t *testing.T) {
	root := projectDir(t)
	testhome.Set(t, root)
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", t.TempDir())
	piDir := filepath.Join(root, "pi-agent")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", piDir)

	if _, err := claude.InstallManagedRule(claude.ProjectScope, "config-path",
		"resolve a config path from the repo root", claude.Registrar{}); err != nil {
		t.Fatal(err)
	}
	for _, row := range RulesPresences(claude.ProjectScope, guardRegistrars()) {
		if row.Harness == "pi" {
			t.Fatalf("a Pi document with no Steer rule carries a row: %#v", row)
		}
	}

	if _, err := claude.SyncStore(claude.ProjectScope, claude.Registrar{}, codex.Registrar{}); err != nil {
		t.Fatal(err)
	}
	row := rulesRowFor(t, RulesPresences(claude.ProjectScope, guardRegistrars()), "pi")
	if row.State != RulesCurrent || row.Expected != 1 {
		t.Fatalf("pi row after the shared document gained the rule = %#v", row)
	}
}

func rulesRowFor(t *testing.T, rows []RulesPresence, id string) RulesPresence {
	t.Helper()
	for _, row := range rows {
		if row.Harness == id {
			return row
		}
	}
	t.Fatalf("no rules row for harness %q in %#v", id, rows)
	return RulesPresence{}
}

// A clone carries a committed store and none of this machine's registrations.
// Every installed harness then runs none of the store's guards and reads
// detached; Pi carries no row until it is installed, then reads detached outside
// the nudge; and a sync brings the row back to the master's own runtime state.
func TestAnInstalledHarnessWithoutTheStoresRegistrationIsDetached(t *testing.T) {
	root := projectDir(t)
	testhome.Set(t, root)
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", t.TempDir())
	piDir := filepath.Join(root, "pi-agent")
	t.Setenv("PI_CODING_AGENT_DIR", piDir)

	content := []byte("#!/usr/bin/env python3\nimport sys\n\ndef main():\n    sys.exit(0)\n\nif __name__ == '__main__':\n    main()\n")
	if _, err := claude.InstallManagedHook(claude.ProjectScope, claude.InstallManagedHookInput{
		HookName: "no-bare-python", Rule: "use python3 instead", Content: content,
		Metadata: claude.HookInstallMetadata{Source: claude.SourceGenerated},
	}, claude.Registrar{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}

	rows := MasterRuntimes(claude.ProjectScope)
	for _, id := range []string{"claude-code", "codex"} {
		row := rowFor(t, rows, id)
		if !row.Detached() || row.Store == "" || row.Stale() || row.RunnerUnapproved() {
			t.Fatalf("%s row = %#v", id, row)
		}
		if !strings.Contains(MasterPhrase(nil, row), "steer hooks sync --scope project") {
			t.Errorf("%s phrase = %q", id, MasterPhrase(nil, row))
		}
	}
	for _, row := range rows {
		if row.Harness == "pi" {
			t.Fatalf("an unregistered Pi carries no row, got %#v", row)
		}
	}
	key, labels, scopes := DetachedMasters(rows)
	if key == "" || len(labels) != 2 || strings.Join(scopes, ",") != "project" {
		t.Fatalf("key %q, labels %q, scopes %q", key, labels, scopes)
	}
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rows = MasterRuntimes(claude.ProjectScope)
	if row := rowFor(t, rows, "pi"); !row.Detached() ||
		!strings.HasSuffix(MasterPhrase(rows, row), "run: steer hooks sync --scope project --harness pi") {
		t.Fatalf("installed Pi row = %#v, phrase %q", row, MasterPhrase(rows, row))
	}
	if withPi, _, _ := DetachedMasters(rows); withPi != key {
		t.Fatalf("an installed Pi changed the nudge key from %q to %q", key, withPi)
	}
	// A Pi that registers a runner elsewhere was set up for Steer, so the nudge names it.
	armed := slices.Clone(rows)
	for i := range armed {
		if armed[i].Harness == "pi" {
			armed[i].Path = filepath.Join(root, "elsewhere", "steer-hooks.py")
		}
	}
	if _, labels, _ := DetachedMasters(armed); len(labels) != 3 {
		t.Fatalf("a registered detached Pi is left out of the nudge: %q", labels)
	}

	if _, err := claude.SyncStore(claude.ProjectScope, claude.Registrar{}, codex.Registrar{}); err != nil {
		t.Fatal(err)
	}
	rows = MasterRuntimes(claude.ProjectScope)
	for _, id := range []string{"claude-code", "codex"} {
		if row := rowFor(t, rows, id); row.State != MasterCurrent {
			t.Errorf("%s after sync = %#v", id, row)
		}
	}
	if key, _, _ := DetachedMasters(rows); key != "" {
		t.Errorf("key after sync = %q", key)
	}

	// With the master file gone, sync cannot repair the scope, so no row reads
	// detached; the registered row names the rebuild through its own state.
	store := rowFor(t, rows, "claude-code").Path
	if err := os.Remove(store); err != nil {
		t.Fatal(err)
	}
	rows = MasterRuntimes(claude.ProjectScope)
	if key, _, _ := DetachedMasters(rows); key != "" {
		t.Errorf("a store with no master reads detached: %q", key)
	}
	if row := rowFor(t, rows, "claude-code"); !row.Stale() ||
		!strings.Contains(MasterPhrase(nil, row), "steer hooks rebuild") {
		t.Errorf("claude-code row without a master = %#v", row)
	}
}

// The notice names drifted sections only, rebuilds each scope once, and keys on
// what drifted, so a different missing rule nudges again.
func TestRulesDriftNamesOnlyDriftedSections(t *testing.T) {
	rows := []RulesPresence{
		{Harness: "claude-code", Scope: "global", Path: "/h/CLAUDE.md", Expected: 2, State: RulesCurrent},
		{Harness: "codex", Scope: "global", Path: "/h/AGENTS.md", Expected: 2, Missing: []string{"config-path"}, State: RulesDrifted},
		{Harness: "pi", Scope: "global", Path: "/h/pi/AGENTS.md", State: RulesUnknown},
		{Harness: "codex", Scope: "project", Path: "AGENTS.md", Extra: []string{"old line"}, State: RulesDrifted},
		{Harness: "pi", Scope: "project", Path: "AGENTS.md", Extra: []string{"old line"}, State: RulesDrifted},
	}
	key, labels, scopes := RulesDrift(rows)
	if len(labels) != 3 || strings.Join(scopes, ",") != "global,project" {
		t.Fatalf("labels = %q, scopes = %q", labels, scopes)
	}
	if !strings.Contains(labels[0], "is missing 1 of 2") || !strings.Contains(labels[1], "1 line(s)") {
		t.Errorf("labels = %q", labels)
	}

	rows[1].Missing = []string{"other-rule"}
	if next, _, _ := RulesDrift(rows); next == key || next == "" {
		t.Errorf("a different missing rule kept the key %q", key)
	}
	if none, _, _ := RulesDrift(rows[:1]); none != "" {
		t.Errorf("a current section produced the key %q", none)
	}

	// The same relative project path in two repositories is two conditions.
	project := rows[3:4]
	projectDir(t)
	first, _, _ := RulesDrift(project)
	projectDir(t)
	if second, _, _ := RulesDrift(project); second == first {
		t.Errorf("two repositories share the key %q", first)
	}
}

func rowFor(t *testing.T, rows []MasterRuntime, harness string) MasterRuntime {
	t.Helper()
	for _, row := range rows {
		if row.Harness == harness {
			return row
		}
	}
	t.Fatalf("no row for harness %q", harness)
	return MasterRuntime{}
}

// A global store registered in Claude Code alone leaves an installed Codex with no
// Steer registration unpushed, since a removed harness reads the same on disk; once
// Codex carries another Steer registration it reads detached, and the stale rebuild
// names the registered harness while Codex holds none.
func TestAGlobalHarnessWithNoSteerRegistrationIsNotDetached(t *testing.T) {
	home := projectDir(t)
	testhome.Set(t, home)
	codexHome := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "no-pi"))
	content := []byte("#!/usr/bin/env python3\nimport sys\n\ndef main():\n    sys.exit(0)\n\nif __name__ == '__main__':\n    main()\n")
	if _, err := claude.InstallManagedHook(claude.GlobalScope, claude.InstallManagedHookInput{
		HookName: "no-bare-python", Rule: "use python3 instead", Content: content,
		Metadata: claude.HookInstallMetadata{Source: claude.SourceGenerated},
	}, claude.Registrar{}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())

	rows := MasterRuntimes(claude.GlobalScope)
	if row := rowFor(t, rows, "codex"); row.Detached() || !row.Installed {
		t.Fatalf("codex row with no Steer registration = %#v", row)
	}
	want := RebuildCommand(claude.GlobalScope) + " --harness claude-code"
	if got := RebuildRepair(rows, claude.GlobalScope); got != want {
		t.Errorf("RebuildRepair = %q, want %q", got, want)
	}

	detached := []MasterRuntime{{Harness: "claude-code", Scope: claude.GlobalScope, State: MasterDetached, Store: "/s"},
		{Harness: "codex", Scope: claude.GlobalScope, State: MasterNotRegistered, Installed: true}}
	if got, want := DetachedRepair(detached, claude.GlobalScope), SyncCommand(claude.GlobalScope)+" --harness claude-code"; got != want {
		t.Errorf("DetachedRepair = %q, want %q", got, want)
	}

	drifted := []RulesPresence{{Harness: "claude-code", Scope: claude.GlobalScope, State: RulesDrifted}}
	if got, want := RulesRepair(drifted, detached, claude.GlobalScope), SyncCommand(claude.GlobalScope)+" --harness claude-code"; got != want {
		t.Errorf("RulesRepair = %q, want %q", got, want)
	}

	if _, err := codex.RegisterCheckHook(claude.GlobalScope, "", "steer check hook --harness codex", 600); err != nil {
		t.Fatal(err)
	}
	if row := rowFor(t, MasterRuntimes(claude.GlobalScope), "codex"); !row.Detached() {
		t.Errorf("codex row with a check runner = %#v, want detached", row)
	}
}

// A dashboard rebuild or sync writes the runner registration and the rules
// sections in one operation, so it reaches a harness whose rules section drifted
// as well as each registered one, and none other while one holds nothing. An
// unarmed Pi that reads detached holds nothing either.
func TestARepairReachesEveryDriftedRulesSection(t *testing.T) {
	g := claude.GlobalScope
	masters := []MasterRuntime{{Harness: "claude-code", Scope: g, State: MasterStale, Path: "/m", Installed: true},
		{Harness: "codex", Scope: g, State: MasterNotRegistered, Installed: true},
		{Harness: "pi", Scope: g, State: MasterNotRegistered, Installed: true}}
	if got := RepairTargets(nil, masters, g); !slices.Equal(got, []string{"claude-code"}) {
		t.Errorf("RepairTargets with no drift = %q, want Claude Code alone", got)
	}
	drifted := []RulesPresence{{Harness: "codex", Scope: g, State: RulesDrifted},
		{Harness: "claude-code", Scope: g, State: RulesDrifted}}
	if got := RepairTargets(drifted, masters, g); !slices.Equal(got, []string{"claude-code", "codex"}) {
		t.Errorf("RepairTargets = %q, want Claude Code and the drifted Codex section", got)
	}
	masters[1].Path, masters[2].Installed = "/m", false
	if got := RepairTargets(drifted, masters, g); got != nil {
		t.Errorf("RepairTargets with every installed harness registered = %q, want nil", got)
	}
	p := claude.ProjectScope
	detached := []MasterRuntime{{Harness: "claude-code", Scope: p, State: MasterDetached, Store: "/s", Installed: true},
		{Harness: "codex", Scope: p, State: MasterDetached, Store: "/s", Installed: true},
		{Harness: "pi", Scope: p, State: MasterDetached, Store: "/s", Installed: true}}
	if got := RepairTargets(nil, detached, p); !slices.Equal(got, []string{"claude-code", "codex"}) {
		t.Errorf("RepairTargets beside an unarmed Pi = %q, want Claude Code and Codex", got)
	}
}
