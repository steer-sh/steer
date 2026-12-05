package copilot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/hookstore"
	"github.com/steer-sh/steer-cli/internal/instructions"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

// isolate points the home, the Copilot home and the working directory at a fresh
// repository, and returns the repository and the Copilot home.
func isolate(t *testing.T) (string, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	copilotHome := filepath.Join(home, ".copilot")
	repo := filepath.Join(root, "repo")
	for _, dir := range []string{copilotHome, filepath.Join(repo, ".git")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	testhome.Set(t, home)
	t.Setenv("COPILOT_HOME", copilotHome)
	t.Chdir(repo)
	return repo, copilotHome
}

// The global master is one PreToolUse hook in a file Steer owns whole, read back
// as registered and removed by deleting the file.
func TestGlobalMasterLivesInItsOwnHookFile(t *testing.T) {
	_, copilotHome := isolate(t)
	r := Registrar{}
	if err := r.RegisterMaster(harness.GlobalScope); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(copilotHome, "hooks", GuardsFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file hookFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	hooks := file.Hooks["PreToolUse"]
	if file.Version != 1 || len(file.Hooks) != 1 || len(hooks) != 1 {
		t.Fatalf("hook file = %s, want version 1 and one PreToolUse hook", raw)
	}
	if hooks[0].Type != "command" || hooks[0].Matcher != MasterMatcher ||
		!strings.HasSuffix(hooks[0].Bash, " --harness copilot") {
		t.Fatalf("hook = %+v, want a command hook running the master for copilot", hooks[0])
	}

	want, err := hookstore.MasterRegistration(harness.GlobalScope, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.RegisteredMasterPath(harness.GlobalScope); err != nil || got != want {
		t.Fatalf("registered master = %q, %v; want %q", got, err, want)
	}
	if stale, err := r.MasterCommandStale(harness.GlobalScope); err != nil || stale {
		t.Fatalf("a fresh registration reads stale = %v, %v", stale, err)
	}

	if err := r.RemoveMaster(harness.GlobalScope); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("hook file still present after removal: %v", err)
	}
	if registered, err := r.MasterRegistered(harness.GlobalScope); err != nil || registered {
		t.Fatalf("registered after removal = %v, %v", registered, err)
	}
}

// A hook file that runs the master in another form reads as stale, so bin install
// rewrites it.
func TestGlobalMasterInAnOldFormIsStale(t *testing.T) {
	_, copilotHome := isolate(t)
	master, err := hookstore.MasterRegistration(harness.GlobalScope, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(copilotHome, "hooks", GuardsFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"version":1,"hooks":{"PreToolUse":[{"type":"command","bash":"python3 ` + master + `"}]}}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if stale, err := (Registrar{}).MasterCommandStale(harness.GlobalScope); err != nil || !stale {
		t.Fatalf("stale = %v, %v; want true", stale, err)
	}

	// A hook naming the legacy store's master is still Steer's: registered, and,
	// once the neutral store is the one in use, stale so bin install repoints it.
	legacy, err := hookstore.LegacyDir(harness.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	legacyHook := `{"version":1,"hooks":{"PreToolUse":[{"type":"command","bash":"python3 ` +
		filepath.ToSlash(filepath.Join(legacy, hookstore.MasterName)) + ` --harness copilot"}]}}`
	if err := os.WriteFile(path, []byte(legacyHook), 0o644); err != nil {
		t.Fatal(err)
	}
	if registered, err := (Registrar{}).MasterRegistered(harness.GlobalScope); err != nil || !registered {
		t.Fatalf("legacy master: registered = %v, %v; want true", registered, err)
	}
	if stale, err := (Registrar{}).MasterCommandStale(harness.GlobalScope); err != nil || !stale {
		t.Fatalf("legacy master: stale = %v, %v; want true", stale, err)
	}

	// The current command under a narrowed matcher is stale too.
	command, err := MasterCommand()
	if err != nil {
		t.Fatal(err)
	}
	narrowed, err := hookFileContent(command)
	if err != nil {
		t.Fatal(err)
	}
	narrowed = []byte(strings.Replace(string(narrowed), `"matcher": ".*"`, `"matcher": "Bash"`, 1))
	if err := os.WriteFile(path, narrowed, 0o644); err != nil {
		t.Fatal(err)
	}
	if stale, err := (Registrar{}).MasterCommandStale(harness.GlobalScope); err != nil || !stale {
		t.Fatalf("narrowed matcher: stale = %v, %v; want true", stale, err)
	}
}

// Global rules go to Copilot CLI's personal instructions file, not to a
// CLAUDE.md under the Copilot home.
func TestGlobalRulesGoToCopilotInstructions(t *testing.T) {
	_, copilotHome := isolate(t)
	r := Registrar{}
	path, err := r.InstructionPath(harness.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(copilotHome, "copilot-instructions.md"); path != want {
		t.Fatalf("instruction path = %q, want %q", path, want)
	}
	if err := r.SetRules([]string{"never do x | do y"}, harness.GlobalScope); err != nil {
		t.Fatal(err)
	}
	if rules, err := instructions.SectionRules(path); err != nil || len(rules) != 1 {
		t.Fatalf("rules = %v, %v; want the one rule", rules, err)
	}
}

// Project scope is Claude Code's registration, which Copilot CLI runs: Steer
// writes no second project hook that would run the master twice.
func TestProjectScopeIsClaudeCodes(t *testing.T) {
	repo, _ := isolate(t)
	r := Registrar{}
	if err := r.RegisterMaster(harness.ProjectScope); err != nil {
		t.Fatal(err)
	}
	if registered, err := (claude.Registrar{}).MasterRegistered(harness.ProjectScope); err != nil || !registered {
		t.Fatalf("Claude Code project registration = %v, %v; want registered", registered, err)
	}
	if registered, err := r.MasterRegistered(harness.ProjectScope); err != nil || !registered {
		t.Fatalf("Copilot project registration = %v, %v; want registered", registered, err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".github")); !os.IsNotExist(err) {
		t.Fatalf("project registration wrote under .github: %v", err)
	}
	got, err := r.InstructionPath(harness.ProjectScope)
	if err != nil {
		t.Fatal(err)
	}
	want, err := (claude.Registrar{}).InstructionPath(harness.ProjectScope)
	if err != nil || got != want {
		t.Fatalf("project instruction path = %q, want Claude Code's %q (%v)", got, want, err)
	}
}

// A file of the user's under the hook file's name, or Steer's file with a hook
// of the user's added, is neither replaced nor deleted.
func TestAnUnownedHookFileIsLeftAlone(t *testing.T) {
	for _, command := range []string{"./lint.sh", "echo steer-hooks.py", "python3 /tmp/steer-hooks.py", "", "timeout", "matcher", "chained"} {
		t.Run(command, func(t *testing.T) {
			_, copilotHome := isolate(t)
			path := filepath.Join(copilotHome, "hooks", GuardsFileName)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			hook := command
			if hook == "" || hook == "timeout" || hook == "matcher" || hook == "chained" {
				// Steer's own command beside one of the user's, or with a field
				// of the user's added.
				own, err := MasterCommand()
				if err != nil {
					t.Fatal(err)
				}
				quoted, _ := json.Marshal(own)
				added := `"},{"type":"command","bash":"./lint.sh`
				switch hook {
				case "timeout":
					added = `","timeoutSec":"60`
				case "chained":
					added = `; ./log.sh`
				case "matcher":
					added = `","matcher":{"user":"setting"},"type":"command`
				}
				hook = string(quoted[1:len(quoted)-1]) + added
			}
			mine := `{"version":1,"hooks":{"PreToolUse":[{"type":"command","bash":"` + hook + `"}]}}`
			if err := os.WriteFile(path, []byte(mine), 0o644); err != nil {
				t.Fatal(err)
			}
			r := Registrar{}
			if err := r.RegisterMaster(harness.GlobalScope); err == nil {
				t.Error("registration replaced a hook file holding a hook Steer did not write")
			}
			if err := r.RemoveMaster(harness.GlobalScope); err == nil {
				t.Error("removal deleted a hook file holding a hook Steer did not write")
			}
			// A known field of another type fails the read itself, which stops
			// bin install with the file's name and rewrites nothing.
			stale, err := r.MasterCommandStale(harness.GlobalScope)
			if stale || (err != nil) != (command == "matcher") {
				t.Errorf("stale = %v, %v; bin install would rewrite the file or misread it", stale, err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != mine {
				t.Fatalf("hook file = %q, %v; want it unchanged", got, err)
			}
		})
	}
}
