package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steer-sh/steer-cli/internal/branchreview"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/gate"
	"github.com/steer-sh/steer-cli/internal/gate/mine"
	"github.com/steer-sh/steer-cli/internal/guard/fixture"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/report"
	"github.com/steer-sh/steer-cli/internal/status"
	"github.com/steer-sh/steer-cli/internal/styles"
)

var fixtureMineDiff string
var fixtureMineSession string
var fixtureMinePath string
var fixtureMineFinding string
var fixtureOut string

// fixtureLabelWidth is the label column for one case's stacked lines.
const fixtureLabelWidth = 11

var fixtureCmd = &cobra.Command{
	Use:   "fixture",
	Short: "Store, replay and mine a guard's test cases",
	Long: `Fixture manages the replayable cases stored beside a guard.

A case is a hook payload plus the outcome it asserts. Stored cases are rerun
whenever the store changes, so a guard's test is evidence rather than a count.`,
}

var fixtureRunCmd = &cobra.Command{
	Use:   "run <hook-name-or-path>",
	Short: "Replay a guard's stored fixtures",
	Long: `Run replays a guard's stored cases twice: against the guard alone, which is
its whole contract, and against the generated master, which is where a guard
actually runs.

Both passes use byte-identical copies in a temporary store, so the operator's
audit log records no synthetic firing.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runStoredFixtures(currentScope(), args[0])
	},
}

var fixtureVerifyCmd = &cobra.Command{
	Use:   "verify",
	Short: "Replay every stored fixture in a scope and record each guard's tested state",
	Long: `verify replays the stored cases of every guard in --scope that carries
fixtures, against the guard alone and against the master, and records the state
each guard earns. A rebuild clears that state, because a guard's cases passed
under the master it replaced.

The automatic hooks update at session start rebuilds the global master and runs
this in the background.`,
	Example: `  steer fixture verify --scope global`,
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := claude.VerifyFixtures(currentScope())
		if err != nil {
			return err
		}
		printFixtureVerification(os.Stdout, result)
		if result.Failed() {
			return fmt.Errorf("fixture verification failed in the %s scope", currentScope())
		}
		return nil
	},
}

var fixtureMineCmd = &cobra.Command{
	Use:   "mine",
	Short: "Reconstruct candidate cases from a stored diff or a transcript",
	Long: `Mine reads a corpus and prints candidate payloads as JSON.

It prints CANDIDATES, never labelled cases. No corpus stores the payload a guard
saw, so every candidate is a reconstruction; and a finding's filename narrows
which hunks could be violations without making any of them one. Selecting the
violating hunk, labelling it and writing the fixture file is the reader's work.`,
	Example: `  steer fixture mine --diff 1737000000-abc-r1.diff --path cli/main.go
  steer fixture mine --diff 1737000000-abc-r1.diff --finding review.txt
  steer fixture mine --session 0f2c1e4a-... -o candidates.json`,
	RunE: func(cmd *cobra.Command, args []string) error {
		diff := strings.TrimSpace(fixtureMineDiff)
		session := strings.TrimSpace(fixtureMineSession)
		path := strings.TrimSpace(fixtureMinePath)
		finding := strings.TrimSpace(fixtureMineFinding)
		if (diff == "") == (session == "") {
			return fmt.Errorf("provide exactly one of --diff or --session")
		}
		if path != "" && finding != "" {
			return fmt.Errorf("provide --path or --finding, not both: --finding reads the file out of the finding itself")
		}
		if finding != "" && session != "" {
			return fmt.Errorf("--finding narrows the hunks of a stored diff, so it needs --diff")
		}
		if diff != "" && finding != "" {
			return mineDiffByFindings(diff, finding)
		}
		if diff != "" {
			return mineDiff(diff, path)
		}
		return mineSession(session)
	},
}

// runStoredFixtures replays one guard's cases and prints both passes.
func runStoredFixtures(scope, identifier string) error {
	hook, err := claude.ResolveHook(scope, identifier)
	if err != nil {
		return err
	}
	file, ok, err := claude.LoadFixtures(scope, hook.Name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no stored fixtures for %s: register it with --fixtures, or use steer test --code/--file", hook.Name)
	}

	result, err := claude.VerifyHookFixtures(scope, hook.Name)
	if err != nil {
		return err
	}
	if result == nil {
		return fmt.Errorf("no stored fixtures for %s", hook.Name)
	}

	fmt.Println()
	fmt.Println(styles.SectionHeader.Render(fmt.Sprintf("Fixtures: %s (%d cases)", hook.Name, len(file.Cases))))
	fmt.Println()
	width := styles.Width()
	for _, c := range result.Cases {
		fmt.Print(styles.Field("case", []string{c.Name}, "  ", fixtureLabelWidth, width))
		fmt.Print(styles.Field("expected", []string{c.Expect}, "  ", fixtureLabelWidth, width))
		fmt.Print(styles.Field("guard alone", []string{passWord(c.IndividualPass, string(c.Individual))}, "  ", fixtureLabelWidth, width))
		fmt.Print(styles.Field("master", []string{masterWord(c)}, "  ", fixtureLabelWidth, width))
		if c.Err != "" {
			fmt.Print(styles.Field("error", []string{c.Err}, "  ", fixtureLabelWidth, width))
		}
		fmt.Println()
	}

	if result.Tested() {
		text := "The guard intercepts its stored cases.\nThis says nothing about a field block being correct."
		if n := result.Shadowed(); n > 0 {
			text += fmt.Sprintf("\n%d case(s) another guard caught first, so this guard is not shown to run through the master.", n)
		}
		fmt.Println(styles.SuccessBox.Render(text))
		return nil
	}
	fmt.Println(styles.ErrorBox.Render(result.NotVerified("master") + "." + blockedAllowRepair(*result, scope)))
	return fmt.Errorf("fixture verification failed for %s", hook.Name)
}

func passWord(pass bool, outcome string) string {
	if pass {
		return outcome + " · as expected"
	}
	return outcome + " · not what the case expects"
}

func masterWord(c fixture.CaseResult) string {
	switch c.MasterState {
	case fixture.MasterVerified:
		return "blocked by this guard"
	case fixture.MasterShadowed:
		return "blocked first by " + c.MasterObjector + " · this guard is not shown to run"
	case fixture.MasterFailed:
		return "allowed · the guard blocks it alone"
	case fixture.MasterBlockedAllow:
		return "blocked by this guard through the master · the case expects allow"
	case fixture.MasterNotRun:
		if c.MasterObjector != "" {
			return "blocked first by " + c.MasterObjector +
				" · not asserted, and " + c.MasterObjector + "'s block is not established as legitimate either"
		}
		if c.Master == "" {
			return "not asserted · another guard may legitimately block it"
		}
		return string(c.Master) + " · not asserted, another guard may legitimately block it"
	default:
		return "not established"
	}
}

// blockedAllowRepair names what to inspect after this guard blocked a case
// labelled allow. It reads the store master, which is the master the run tested,
// and never the registered one: a detached registration explains nothing about
// the artifact the runner just executed.
func blockedAllowRepair(r fixture.Report, scope string) string {
	if r.BlockedAllow() == 0 {
		return ""
	}
	agrees, err := claude.MasterEmbedsGuard(scope, r.Hook)
	if err != nil {
		return "\nThe source this master embeds could not be compared: " + err.Error()
	}
	if !agrees {
		return "\nThe master embeds a different source for this guard than the store file holds." +
			"\nRun " + status.RebuildRepair(status.MasterRuntimes(scope), scope) + " to restore source agreement." +
			"\nThat restores agreement; it does not establish that the difference caused this."
	}
	return "\nThis guard's source matches the tested master, so the cause is not source drift." +
		"\nInspect payload normalization, execution context and state, and the case's own expectation." +
		"\nThose are candidates, not an exhaustive list."
}

// storedDiff is a parsed review diff and the corpus whose review stored it.
type storedDiff struct {
	source string
	corpus string
	hunks  []fixture.Hunk
	trunc  fixture.Truncation
}

// readStoredDiff resolves a review row's diff_file, or a path, and parses it. A
// bare name is looked up in the commit review's diff directory, then in the
// branch review writer's, then in the branch store the miners read beside the
// gate's state directory. The corpus is the one whose directory holds the diff;
// a path outside all of them names no corpus.
func readStoredDiff(name string) (storedDiff, error) {
	cfg := gateConfig()
	dirs := []string{cfg.DiffDir(), filepath.Join(branchreview.Dir(), "diffs")}
	if mined := filepath.Join(mine.BranchReviewDirFor(cfg.StateDir), "diffs"); mined != dirs[1] {
		dirs = append(dirs, mined)
	}
	corpusOf := func(i int) string {
		if i == 0 {
			return mine.CorpusReviewFindings
		}
		return mine.CorpusBranchFindings
	}
	d := storedDiff{source: name}
	if !filepath.IsAbs(name) && !strings.ContainsRune(name, filepath.Separator) {
		d.source = ""
		for i, dir := range dirs {
			if path := filepath.Join(dir, name); isFile(path) {
				d.source, d.corpus = path, corpusOf(i)
				break
			}
		}
		if d.source == "" {
			return storedDiff{}, fmt.Errorf("failed to read the stored diff: %s is in none of %s",
				name, strings.Join(dirs, ", "))
		}
	} else if abs, err := filepath.Abs(name); err == nil {
		for i, dir := range dirs {
			if absDir, err := filepath.Abs(dir); err == nil && filepath.Dir(abs) == absDir {
				d.corpus = corpusOf(i)
				break
			}
		}
	}
	data, err := os.ReadFile(d.source)
	if err != nil {
		return storedDiff{}, fmt.Errorf("failed to read the stored diff: %w", err)
	}
	d.hunks, d.trunc, err = fixture.ParseDiff(string(data))
	if err != nil {
		return storedDiff{}, err
	}
	return d, nil
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// readFindingText takes the flag value as a file when one exists at that path,
// and as the finding text otherwise.
func readFindingText(value string) (string, error) {
	if info, err := os.Stat(value); err == nil && !info.IsDir() {
		data, err := os.ReadFile(value)
		if err != nil {
			return "", fmt.Errorf("failed to read the finding: %w", err)
		}
		return string(data), nil
	}
	return value, nil
}

// mineDiffByFindings groups the candidates by the finding that narrows them.
// Each finding is its own group: a reply holding several findings names several
// files, and pooling them would let one finding's file answer for another.
func mineDiffByFindings(name, findingValue string) error {
	text, err := readFindingText(findingValue)
	if err != nil {
		return err
	}
	findings, err := gate.ParseFindings(text)
	if err != nil {
		return fmt.Errorf("failed to read the finding: %w", err)
	}
	if len(findings) == 0 {
		return fmt.Errorf("the finding text holds no finding block, so it narrows nothing")
	}

	diff, err := readStoredDiff(name)
	if err != nil {
		return err
	}
	hunks, trunc := diff.hunks, diff.trunc

	groups := make([]map[string]any, 0, len(findings))
	for _, f := range findings {
		cited := gate.CleanPath(f.File)
		group := map[string]any{
			"index":      f.Index,
			"severity":   f.Severity,
			"file":       cited,
			"claim":      f.Claim,
			"fails_when": f.FailsWhen,
		}
		if !fixture.Complete(hunks, trunc, cited) {
			group["complete"] = false
			group["candidates"] = []map[string]any{}
			group["reason"] = fmt.Sprintf("the stored diff does not carry %s: the review harness dropped it to fit its budget, so no fixture can be built from it", cited)
		} else {
			group["complete"] = true
			group["candidates"] = candidateRows(fixture.HunksFor(hunks, cited), &fixture.Source{
				Corpus:       diff.corpus,
				DiffFile:     filepath.Base(diff.source),
				FindingIndex: f.Index,
				FindingClaim: f.Claim,
			})
		}
		groups = append(groups, group)
	}

	return emitJSON(map[string]any{
		"source":        diff.source,
		"dropped_files": trunc.DroppedFiles,
		"stat_only":     trunc.StatOnly,
		"findings":      groups,
	})
}

func mineDiff(name, path string) error {
	diff, err := readStoredDiff(name)
	if err != nil {
		return err
	}
	hunks, trunc := diff.hunks, diff.trunc
	selected := hunks
	if path != "" {
		selected = fixture.HunksFor(hunks, path)
		if !fixture.Complete(hunks, trunc, path) {
			return fmt.Errorf("the stored diff does not carry %s: the review harness dropped it to fit its budget, so no fixture can be built from it", path)
		}
	}

	out := map[string]any{
		"source":        diff.source,
		"dropped_files": trunc.DroppedFiles,
		"stat_only":     trunc.StatOnly,
		"candidates":    candidateRows(selected, &fixture.Source{Corpus: diff.corpus, DiffFile: filepath.Base(diff.source)}),
	}
	return emitJSON(out)
}

func candidateRows(hunks []fixture.Hunk, src *fixture.Source) []map[string]any {
	rows := make([]map[string]any, 0, len(hunks))
	for _, h := range hunks {
		row := map[string]any{
			"path":         h.Path,
			"hunk":         h.Index,
			"header":       h.Header,
			"new_file":     h.NewFile,
			"deleted_file": h.DeletedFile,
			"origin":       fixture.OriginReconstructed,
		}
		if src != nil {
			row["source"] = *src
		}
		if h.Skip != "" {
			row["skip"] = h.Skip
		} else {
			row["payload"] = h.Payload
		}
		rows = append(rows, row)
	}
	return rows
}

func mineSession(id string) error {
	calls, err := fixture.FromSession(report.Adapters(harness.Unknown), id)
	if err != nil {
		return err
	}
	rows := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		rows = append(rows, map[string]any{
			"command": call.Command,
			"payload": call.Payload,
			"origin":  fixture.OriginReconstructed,
		})
	}
	return emitJSON(map[string]any{"session": id, "candidates": rows})
}

func emitJSON(value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if strings.TrimSpace(fixtureOut) != "" {
		return os.WriteFile(fixtureOut, data, 0o644)
	}
	_, err = os.Stdout.Write(data)
	return err
}

func init() {
	rootCmd.AddCommand(fixtureCmd)
	fixtureCmd.AddCommand(fixtureRunCmd)
	fixtureCmd.AddCommand(fixtureVerifyCmd)
	fixtureCmd.AddCommand(fixtureMineCmd)
	fixtureMineCmd.Flags().StringVar(&fixtureMineDiff, "diff", "", "A commit or branch review row's diff_file, or a path to a stored diff")
	fixtureMineCmd.Flags().StringVar(&fixtureMineSession, "session", "", "A session id to re-read from the harnesses' transcripts")
	fixtureMineCmd.Flags().StringVar(&fixtureMinePath, "path", "", "The file a finding names, narrowing the candidate hunks")
	fixtureMineCmd.Flags().StringVar(&fixtureMineFinding, "finding", "", "A reviewer finding, as text or a file, whose FILE: narrows the candidate hunks")
	fixtureMineCmd.Flags().StringVarP(&fixtureOut, "out", "o", "", "Write the candidates to a file instead of stdout")
}
