package status

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/steer-sh/steer-cli/internal/checks"
	"github.com/steer-sh/steer-cli/internal/checkscope"
	"github.com/steer-sh/steer-cli/internal/copilot"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

// A run the repository lock turned away carries no result of its own, so it is
// reported beside the run that held the repository and never in place of it.
func TestCheckRunOfKeepsTheHolderAheadOfARefusal(t *testing.T) {
	held := checks.OracleRun{RunID: "held", Source: checks.SourceStop, Harness: "claude-code",
		Outcome: checks.OutcomePassed, Disposition: "allow", Finished: time.Unix(1700, 0)}
	refused := checks.OracleRun{RunID: "refused", Source: checks.SourceRun,
		Outcome: checks.OutcomeNotExecuted, ConcurrentWith: "held", Finished: time.Unix(1800, 0)}

	run := CheckRunOf(&held, &refused)
	if run.RunID != "held" || run.Outcome != checks.OutcomePassed {
		t.Fatalf("run %+v; want the holder's own result", run)
	}
	if run.Finished != 1700 || run.RefusedAfter != 1800 {
		t.Fatalf("run %+v; want the refusal recorded beside the holder", run)
	}
	if phrase := CheckRunPhrase(run); !strings.Contains(phrase, checks.OutcomePassed) ||
		!strings.Contains(phrase, "turned away") {
		t.Fatalf("phrase %q; want the holder's result and the refusal after it", phrase)
	}

	only := CheckRunOf(nil, &refused)
	if only.RunID != "refused" || only.RefusedAfter != 0 {
		t.Fatalf("run %+v; want the refusal itself when no run on record executed", only)
	}
	if CheckRunOf(nil, nil) != nil {
		t.Fatal("an empty history produced a run")
	}
}

// Registration, this machine's authorization and an observed execution are three
// readings. A repository that declares checks nothing validated reports them as
// never replayed with no execution, which is not a pass.
func TestCollectChecksReadsRegistrationAdoptionAndExecutionApart(t *testing.T) {
	testhome.Set(t, t.TempDir())
	root := t.TempDir()
	if _, _, err := checks.Init(root); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m, err := checks.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	m.Checks = append(m.Checks, checks.Declaration{ID: "no-count", Kind: checks.KindScript,
		Script: ".steer/checks/no-count.sh"})
	if err := checks.Save(root, m); err != nil {
		t.Fatal(err)
	}

	c := collectChecks(root)
	if !c.Manifest || c.Adopted || c.Armed() {
		t.Fatalf("tier %+v; want a manifest with no authorization here", c)
	}
	if c.LatestRun != nil {
		t.Fatalf("latest run %+v; want none recorded", c.LatestRun)
	}
	if len(c.Runner) != 4 {
		t.Fatalf("runner rows %+v; want both harnesses in both scopes", c.Runner)
	}
	for _, a := range c.Runner {
		if a.Registered || a.Resolvable != ResolveNotRegistered || a.ObservedCorpus != checkCorpus {
			t.Errorf("runner row %+v; want an unregistered row naming its own stream", a)
		}
		if a.Harness == "codex" && a.Trust != TrustUnknown {
			t.Errorf("codex trust %q; Steer reads no Stop trust record", a.Trust)
		}
	}
	if len(c.Checks) != 1 {
		t.Fatalf("checks %+v; want the one declaration", c.Checks)
	}
	row := c.Checks[0]
	if row.Validation != ValidationNone || row.Execution != ExecutionUnobserved || row.Passed() {
		t.Fatalf("row %+v; want a check never tested and never observed", row)
	}
	if phrase := CheckPhrase(row); !strings.Contains(phrase, "never tested") ||
		!strings.Contains(phrase, "no execution recorded") {
		t.Fatalf("phrase %q; want both readings named", phrase)
	}
	if phrase := CheckAdoptionPhrase(c); !strings.Contains(phrase, "steer check adopt") {
		t.Fatalf("phrase %q; want the command that authorizes this repository", phrase)
	}
}

// Outside a repository there is nothing to adopt and nothing declared, and a
// registered runner is still machine state worth reading back.
func TestCollectChecksOutsideARepositoryStillReadsTheRunner(t *testing.T) {
	testhome.Set(t, t.TempDir())
	c := collectChecks("")
	if c.Repo != "" || c.Manifest || len(c.Checks) != 0 {
		t.Fatalf("tier %+v; want nothing declared", c)
	}
	if len(c.Runner) != 4 {
		t.Fatalf("runner rows %+v; want the registration read anyway", c.Runner)
	}
	if phrase := CheckAdoptionPhrase(c); !strings.Contains(phrase, "not inside a repository") {
		t.Fatalf("phrase %q; want the reader told there is no repository here", phrase)
	}
}

// Copilot CLI's global runner row is effective, and arms Copilot for a check-tier
// record, only while its hook carries no matcher, as Steer writes it.
func TestCopilotRunnerUnderAMatcherIsNotEffective(t *testing.T) {
	home := t.TempDir()
	testhome.Set(t, home)
	t.Setenv("COPILOT_HOME", filepath.Join(home, ".copilot"))
	path := filepath.Join(home, ".copilot", "hooks", copilot.RunnerFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		matcher   string
		effective bool
	}{{"", true}, {`,"matcher":"Bash"`, false}} {
		file := `{"version":1,"hooks":{"Stop":[{"type":"command","bash":"steer ` + copilot.RunnerArgs +
			`","timeoutSec":` + strconv.Itoa(checks.RegisteredHookTimeout()) + c.matcher + `}]}}`
		if err := os.WriteFile(path, []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
		var rows int
		for _, row := range collectChecks("").Runner {
			if row.Harness == "copilot" {
				rows++
				if row.Scope != "global" || !row.Registered || row.Effective != c.effective {
					t.Errorf("matcher %q: row %+v; want registered at global scope, effective %v", c.matcher, row, c.effective)
				}
			}
		}
		if rows != 1 {
			t.Errorf("matcher %q: %d Copilot runner rows, want the one global row", c.matcher, rows)
		}
		if armed, _ := checkscope.Armed(""); slices.Contains(armed, harness.Copilot) != c.effective {
			t.Errorf("matcher %q: armed %v; want copilot %v", c.matcher, armed, c.effective)
		}
	}
}
