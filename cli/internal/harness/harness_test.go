package harness

import (
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// fakeHome points os.UserHomeDir at a test directory. It sets both variables
// because Go reads USERPROFILE on Windows and HOME everywhere else.
func fakeHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", dir)
	} else {
		t.Setenv("HOME", dir)
	}
	return dir
}

func TestParseAcceptsAliasAndRejectsUnknown(t *testing.T) {
	for name, want := range map[string]ID{
		"claude":      ClaudeCode,
		"claude-code": ClaudeCode,
		"  Codex ":    Codex,
		"pi":          Pi,
	} {
		got, err := Parse(name)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %q, %v; want %q, nil", name, got, err, want)
		}
	}
	if _, err := Parse("cursor"); err == nil {
		t.Error("Parse(\"cursor\") returned no error")
	}
}

func TestDetectReadsTheSessionMarker(t *testing.T) {
	t.Setenv("STEER_HARNESS", "")
	for _, h := range All() {
		t.Setenv(h.DetectEnv, "")
		if h.HookEnv != "" {
			t.Setenv(h.HookEnv, "")
		}
	}
	if got := Detect(); got != Unknown {
		t.Errorf("Detect with no marker = %q; want Unknown", got)
	}
	// A Copilot CLI hook process carries its hook marker and not the session's.
	t.Setenv(CopilotHookEnv, "1")
	if got := Detect(); got != Copilot {
		t.Errorf("Detect in a Copilot hook = %q; want %q", got, Copilot)
	}
	t.Setenv("COPILOT_AGENT_SESSION_ID", "0e8b8e48-c1dd-49d7-b265-abf2d2634145")
	if got := Detect(); got != Copilot {
		t.Errorf("Copilot's session and hook markers together = %q; want %q", got, Copilot)
	}
	t.Setenv("CLAUDECODE", "1")
	if got := Detect(); got != Unknown {
		t.Errorf("a Copilot hook inside Claude Code detected as %q; want Unknown", got)
	}
	t.Setenv("CLAUDECODE", "")
	t.Setenv("COPILOT_AGENT_SESSION_ID", "")
	t.Setenv(CopilotHookEnv, "")
	t.Setenv("PI_CODING_AGENT", "true")
	if got := Detect(); got != Pi {
		t.Errorf("Detect with PI_CODING_AGENT = %q; want %q", got, Pi)
	}
	t.Setenv("CLAUDECODE", "1")
	if got := Detect(); got != Unknown {
		t.Errorf("Pi inside Claude Code detected as %q; a nested session must be Unknown", got)
	}
	t.Setenv("CLAUDECODE", "")
	t.Setenv("PI_CODING_AGENT", "")
	t.Setenv("CODEX_SESSION_ID", "01a055bc-8abe-7d31-8a36-70a36665e791")
	if got := Detect(); got != Codex {
		t.Errorf("Detect with CODEX_SESSION_ID = %q; want %q", got, Codex)
	}
	t.Setenv("CLAUDECODE", "1")
	if got := Detect(); got != Unknown {
		t.Errorf("two markers detected as %q; a nested session must be Unknown", got)
	}
	t.Setenv("CODEX_SESSION_ID", "")
	if got := Detect(); got != ClaudeCode {
		t.Errorf("Detect with CLAUDECODE = %q; want %q", got, ClaudeCode)
	}
	t.Setenv("CODEX_SESSION_ID", "01a055bc-8abe-7d31-8a36-70a36665e791")
	t.Setenv("STEER_HARNESS", "codex")
	if got := Detect(); got != Codex {
		t.Errorf("STEER_HARNESS did not override the session marker: got %q", got)
	}
}

func TestParseOrDetectFallsBackToDetection(t *testing.T) {
	t.Setenv("STEER_HARNESS", "codex")
	got, err := ParseOrDetect("")
	if err != nil || got != Codex {
		t.Fatalf("ParseOrDetect(\"\") = %q, %v; want %q, nil", got, err, Codex)
	}
	if got, err := ParseOrDetect("claude"); err != nil || got != ClaudeCode {
		t.Errorf("an explicit name lost to detection: got %q, %v", got, err)
	}
}

func TestConfigDirHonorsScopeAndHomeOverride(t *testing.T) {
	codex, _ := Get(Codex)
	t.Setenv("CODEX_HOME", "/elsewhere/codex")
	got, err := codex.ConfigDir(GlobalScope, "/repo")
	if err != nil || got != "/elsewhere/codex" {
		t.Errorf("global Codex dir = %q, %v; want the CODEX_HOME override", got, err)
	}
	got, err = codex.ConfigDir(ProjectScope, "/repo")
	if err != nil || got != filepath.Join("/repo", ".codex") {
		t.Errorf("project Codex dir = %q, %v", got, err)
	}
	if _, err := codex.ConfigDir("user", "/repo"); err == nil {
		t.Error("an invalid scope returned no error")
	}

	claude, _ := Get(ClaudeCode)
	home := fakeHome(t)
	got, err = claude.ConfigDir(GlobalScope, "/repo")
	if err != nil || got != filepath.Join(home, ".claude") {
		t.Errorf("global Claude dir = %q, %v", got, err)
	}

	// Pi is the one entry whose global directory is not its project one: the
	// config lives under ~/.pi/agent while a repository carries .pi.
	pi, _ := Get(Pi)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	got, err = pi.ConfigDir(GlobalScope, "/repo")
	if err != nil || got != filepath.Join(home, ".pi", "agent") {
		t.Errorf("global Pi dir = %q, %v; want ~/.pi/agent", got, err)
	}
	got, err = pi.ConfigDir(ProjectScope, "/repo")
	if err != nil || got != filepath.Join("/repo", ".pi") {
		t.Errorf("project Pi dir = %q, %v", got, err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", "/elsewhere/pi")
	got, err = pi.ConfigDir(GlobalScope, "/repo")
	if err != nil || got != "/elsewhere/pi" {
		t.Errorf("global Pi dir = %q, %v; want the PI_CODING_AGENT_DIR override", got, err)
	}
}

func TestEveryRegistryEntryIsComplete(t *testing.T) {
	all := All()
	if len(all) != len(registry) {
		t.Fatalf("All returned %d entries; the registry holds %d", len(all), len(registry))
	}
	for _, h := range all {
		if h.ID == Unknown || h.DisplayName == "" || h.InstructionFile == "" ||
			h.ConfigDirName == "" || h.DetectEnv == "" {
			t.Errorf("%+v is missing a required field", h)
		}
	}
}

// Pi registers tool-call hooks, and every harness but Claude Code reviews hook
// trust.
// pins existing behaviour
func TestHarnessCapabilities(t *testing.T) {
	codex, _ := Get(Codex)
	claude, _ := Get(ClaudeCode)
	pi, _ := Get(Pi)
	if !pi.Capabilities.HookRegistration {
		t.Error("Pi lost its tool-call hook registration capability")
	}
	if !codex.Capabilities.TrustReview || !pi.Capabilities.TrustReview ||
		claude.Capabilities.TrustReview {
		t.Error("trust review is the posture of every harness but Claude Code")
	}
}

// TestRecordedNamesCopilotForAClaudeHookItRuns pins the one rule every hook entry
// point records a harness by: Copilot CLI's hook marker turns a Claude Code
// invocation into Copilot's work and leaves every other harness alone.
func TestRecordedNamesCopilotForAClaudeHookItRuns(t *testing.T) {
	t.Setenv(CopilotHookEnv, "")
	if got := Recorded(ClaudeCode); got != ClaudeCode {
		t.Fatalf("Recorded(claude-code) without the marker = %q", got)
	}
	t.Setenv(CopilotHookEnv, "1")
	for in, want := range map[ID]ID{ClaudeCode: Copilot, Codex: Codex, Pi: Pi, Copilot: Copilot} {
		if got := Recorded(in); got != want {
			t.Errorf("Recorded(%s) with the marker = %q, want %q", in, got, want)
		}
	}
}

// TestProjectRunnersNameTheBorrowers pins that a Claude Code project registration
// also records Copilot CLI's work, and that no other harness's does.
func TestProjectRunnersNameTheBorrowers(t *testing.T) {
	want := map[ID][]ID{ClaudeCode: {ClaudeCode, Copilot}, Codex: {Codex}, Pi: {Pi}, Copilot: {Copilot}}
	for id, runners := range want {
		if got := ProjectRunners(id); !slices.Equal(got, runners) {
			t.Fatalf("ProjectRunners(%s) = %v, want %v", id, got, runners)
		}
	}
}
