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
	narrowed, err := guardsFile.content(command, 0)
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

// The global commit gate is one PreToolUse hook running Claude Code's review
// under Bash with the reviewer's wall clock, and the Stop runner one Stop hook
// running Claude Code's runner with its timeout, each in a file Steer owns whole
// beside the guards file. Project scope is Claude Code's registration and writes
// nothing.
func TestGlobalChannelsLiveInTheirOwnHookFiles(t *testing.T) {
	for _, c := range []struct {
		file       string
		args       string
		event      string
		matcher    string
		projectErr error
		others     []string
		register   func(scope, command string, timeout int) (string, error)
		arming     func(scope string) Arming
		remove     func(scope string) (string, bool, error)
	}{
		{GateFileName, GateArgs, "PreToolUse", "Bash", ErrProjectGate,
			[]string{"steer commit-gate review-codex", "steer commit-gate review"},
			RegisterCommitGate, CommitGateArming, RemoveCommitGate},
		{RunnerFileName, RunnerArgs, "Stop", "", ErrProjectRunner,
			[]string{"steer check hook --harness claude-code", "steer check hook --harness copilot --unless-project-runner"},
			RegisterCheckRunner, CheckRunnerArming, RemoveCheckRunner},
	} {
		t.Run(c.file, func(t *testing.T) {
			repo, copilotHome := isolate(t)
			command := "steer " + c.args
			if _, err := c.register(harness.ProjectScope, command, 460); err != c.projectErr {
				t.Fatalf("project registration = %v, want %v", err, c.projectErr)
			}
			if _, err := os.Stat(filepath.Join(repo, ".github")); !os.IsNotExist(err) {
				t.Fatalf("project registration wrote under .github: %v", err)
			}
			for _, other := range c.others {
				if _, err := c.register(harness.GlobalScope, other, 460); err == nil {
					t.Fatalf("registered %q, which is not the command that stands aside for a project registration", other)
				}
			}
			path, err := c.register(harness.GlobalScope, command, 460)
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(copilotHome, "hooks", c.file); path != want {
				t.Fatalf("hook file = %q, want %q", path, want)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var file writtenFile
			if err := json.Unmarshal(raw, &file); err != nil {
				t.Fatal(err)
			}
			want := writtenHook{Type: "command", Bash: command, Matcher: c.matcher, TimeoutSec: 460}
			if hooks := file.Hooks[c.event]; file.Version != 1 || len(file.Hooks) != 1 || len(hooks) != 1 || hooks[0] != want {
				t.Fatalf("hook file = %s, want version 1 and the one %s hook %+v", raw, c.event, want)
			}
			arming := c.arming(harness.GlobalScope)
			if !arming.Registered || !arming.Effective() || !arming.Owned || arming.Timeout != 460 || arming.Command != command {
				t.Fatalf("arming = %+v, want the registered, owned hook", arming)
			}
			if c.arming(harness.ProjectScope).Registered {
				t.Fatal("the global file reads as a project registration")
			}
			if registered, err := (Registrar{}).MasterRegistered(harness.GlobalScope); err != nil || registered {
				t.Fatalf("the file reads as a guard master registration: %v, %v", registered, err)
			}

			if _, removed, err := c.remove(harness.GlobalScope); err != nil || !removed {
				t.Fatalf("removal = %v, %v", removed, err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("hook file still present after removal: %v", err)
			}
			if _, removed, err := c.remove(harness.GlobalScope); err != nil || removed {
				t.Fatalf("a second removal = %v, %v; want nothing removed", removed, err)
			}
		})
	}
}

// A gate or runner hook carrying no positive timeoutSec reads as Copilot CLI's
// default wall clock, so a short-timeout diagnostic can name it, and it still
// reads as Steer's own file.
func TestAnUntimedChannelHookReadsAsCopilotsDefault(t *testing.T) {
	for _, c := range []struct {
		file   ownedFile
		args   string
		arming func(scope string) Arming
	}{
		{gateFile, GateArgs, CommitGateArming},
		{runnerFile, RunnerArgs, CheckRunnerArming},
	} {
		for _, timeout := range []string{"", `,"timeoutSec":0`} {
			t.Run(c.file.name+timeout, func(t *testing.T) {
				_, copilotHome := isolate(t)
				path := filepath.Join(copilotHome, "hooks", c.file.name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				matcher := ""
				if c.file.matcher != "" {
					matcher = `,"matcher":"` + c.file.matcher + `"`
				}
				body := `{"version":1,"hooks":{"` + c.file.event + `":[{"type":"command","bash":"steer ` +
					c.args + `"` + matcher + timeout + `}]}}`
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
				a := c.arming(harness.GlobalScope)
				if !a.Registered || !a.Owned || a.Timeout != DefaultHookTimeout {
					t.Fatalf("arming = %+v, want an owned hook with timeout %d", a, DefaultHookTimeout)
				}
			})
		}
	}
}

// A file of the user's under a hook file's name, or Steer's file with a hook of
// the user's added, is neither replaced nor deleted.
func TestAnUnownedHookFileIsLeftAlone(t *testing.T) {
	channels := []struct {
		file     ownedFile
		own      func() (string, error)
		register func() error
		remove   func() error
		// rewrites reports whether bin install would rewrite the file.
		rewrites func() (bool, error)
	}{
		{
			file:     guardsFile,
			own:      MasterCommand,
			register: func() error { return Registrar{}.RegisterMaster(harness.GlobalScope) },
			remove:   func() error { return Registrar{}.RemoveMaster(harness.GlobalScope) },
			rewrites: func() (bool, error) { return Registrar{}.MasterCommandStale(harness.GlobalScope) },
		},
		{
			file: gateFile,
			own:  func() (string, error) { return "steer " + GateArgs, nil },
			register: func() error {
				_, err := RegisterCommitGate(harness.GlobalScope, "steer "+GateArgs, 460)
				return err
			},
			remove: func() error { _, _, err := RemoveCommitGate(harness.GlobalScope); return err },
			rewrites: func() (bool, error) {
				a := CommitGateArming(harness.GlobalScope)
				return a.Registered && a.Owned, nil
			},
		},
		{
			file: runnerFile,
			own:  func() (string, error) { return "steer " + RunnerArgs, nil },
			register: func() error {
				_, err := RegisterCheckRunner(harness.GlobalScope, "steer "+RunnerArgs, 630)
				return err
			},
			remove: func() error { _, _, err := RemoveCheckRunner(harness.GlobalScope); return err },
			rewrites: func() (bool, error) {
				a := CheckRunnerArming(harness.GlobalScope)
				return a.Registered && a.Owned, nil
			},
		},
	}
	for _, channel := range channels {
		for _, command := range []string{"./lint.sh", "echo steer-hooks.py", "python3 /tmp/steer-hooks.py", "", "timeout", "matcher", "chained"} {
			t.Run(channel.file.name+"/"+command, func(t *testing.T) {
				_, copilotHome := isolate(t)
				path := filepath.Join(copilotHome, "hooks", channel.file.name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				hook := command
				if hook == "" || hook == "timeout" || hook == "matcher" || hook == "chained" {
					// Steer's own command beside one of the user's, or with a field
					// of the user's added.
					own, err := channel.own()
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
				mine := `{"version":1,"hooks":{"` + channel.file.event + `":[{"type":"command","bash":"` + hook + `"}]}}`
				if err := os.WriteFile(path, []byte(mine), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := channel.register(); err == nil {
					t.Error("registration replaced a hook file holding a hook Steer did not write")
				}
				if err := channel.remove(); err == nil {
					t.Error("removal deleted a hook file holding a hook Steer did not write")
				}
				// A known field of another type fails the guards file's read itself,
				// which stops bin install with the file's name and rewrites nothing.
				rewrites, err := channel.rewrites()
				wantErr := command == "matcher" && channel.file.name == GuardsFileName
				if rewrites || (err != nil) != wantErr {
					t.Errorf("rewrites = %v, %v; bin install would rewrite the file or misread it", rewrites, err)
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != mine {
					t.Fatalf("hook file = %q, %v; want it unchanged", got, err)
				}
			})
		}
	}
}
