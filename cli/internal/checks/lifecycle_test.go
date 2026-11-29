package checks

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/steer-sh/steer-cli/internal/archive"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

const noCountScript = `#!/usr/bin/env bash
set -euo pipefail
if grep -rnE 'echo .*[0-9]+ tests' src; then
  echo "literal test count printed" >&2
  exit 1
fi
`

func exitCode(n int) *int { return &n }

// checkRepo makes a repository holding an initialized store and one script,
// and points the evidence root at a temporary home.
func checkRepo(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("replay needs bash")
	}
	testhome.Set(t, t.TempDir())
	root := t.TempDir()
	if _, _, err := Init(root); err != nil {
		t.Fatalf("Init: %v", err)
	}
	writeFile(t, root, ".steer/checks/no-count.sh", script)
	return root
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeCases(t *testing.T, root, id string, cases ...Case) {
	t.Helper()
	data, err := json.Marshal(CaseFile{Version: CasesVersion, Cases: cases})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, ".steer/checks/cases/"+id+".json", string(data))
}

func goodCase() Case {
	return Case{Name: "clean", ExitCode: exitCode(0), Provenance: "planted",
		Files: map[string]string{"src/run.sh": "echo \"tests passed\"\n"}}
}

func defectCase(diagnostic string) Case {
	return Case{Name: "literal-count", ExitCode: exitCode(1), Diagnostic: diagnostic, Provenance: "planted",
		Files: map[string]string{"src/run.sh": "echo \"42 tests passed\"\n"}}
}

var noCount = Declaration{ID: "no-count", Kind: KindScript, Script: ".steer/checks/no-count.sh"}

// A check is declared only after it passes its known-good case and fails its
// defect case with the named diagnostic; either way the run is recorded.
func TestAddDeclaresACheckOnlyAfterItsCasesValidate(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	run, err := Add(root, noCount)
	if err != nil {
		t.Fatalf("Add: %v (run %+v)", err, run)
	}
	if run.Verdict != VerdictValidated || len(run.Cases) != 2 {
		t.Fatalf("verdict %s with %d cases; want validated with 2", run.Verdict, len(run.Cases))
	}
	m, _ := Load(root)
	if len(m.Checks) != 1 || m.Checks[0].ID != "no-count" {
		t.Fatalf("manifest %+v; want no-count declared", m.Checks)
	}
	history, err := History(root)
	if err != nil || len(history) != 1 || history[0].Verdict != VerdictValidated {
		t.Fatalf("history %+v err %v; want one validated run", history, err)
	}
}

// A failure that prints something other than the named diagnostic does not
// validate the check, and the check stays undeclared.
func TestAFailureWithTheWrongDiagnosticDoesNotValidate(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("stale number"))
	run, err := Add(root, noCount)
	if !errors.Is(err, ErrNotValidated) {
		t.Fatalf("Add err = %v; want ErrNotValidated", err)
	}
	if run.Verdict != VerdictFailed {
		t.Fatalf("verdict %s; want failed", run.Verdict)
	}
	var defect CaseResult
	for _, c := range run.Cases {
		if c.Name == "literal-count" {
			defect = c
		}
	}
	if defect.Outcome != OutcomeMismatched || !strings.Contains(defect.Reason, "stale number") {
		t.Fatalf("defect case %+v; want a mismatch naming the missing diagnostic", defect)
	}
	if m, _ := Load(root); len(m.Checks) != 0 {
		t.Fatalf("a failed check was declared: %+v", m.Checks)
	}
	if history, _ := History(root); len(history) != 1 || history[0].Verdict != VerdictFailed {
		t.Fatalf("history %+v; want the failed run recorded", history)
	}
}

// A missing command or a failed setup cannot stand in for the defect the check
// exists to find: the case is invalid and the run is unavailable.
func TestAnUnrunnableCommandOrSetupIsUnavailableNotAFailure(t *testing.T) {
	root := checkRepo(t, "#!/usr/bin/env bash\nsteer-no-such-tool src\n")
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	run, err := Add(root, noCount)
	if !errors.Is(err, ErrNotValidated) || run.Verdict != VerdictUnavailable {
		t.Fatalf("missing command: verdict %s err %v; want unavailable", run.Verdict, err)
	}
	for _, c := range run.Cases {
		if c.Outcome != OutcomeInvalid || !strings.Contains(c.Reason, "127") {
			t.Errorf("case %+v; want invalid with exit 127", c)
		}
	}

	root = checkRepo(t, noCountScript)
	bad := defectCase("literal test count")
	bad.Setup = "false"
	writeCases(t, root, "no-count", goodCase(), bad)
	run, _ = Add(root, noCount)
	if run.Verdict != VerdictUnavailable {
		t.Fatalf("failed setup: verdict %s; want unavailable", run.Verdict)
	}
	for _, c := range run.Cases {
		if c.Name == "literal-count" && (c.Outcome != OutcomeInvalid || !strings.Contains(c.Reason, "setup exited 1")) {
			t.Errorf("setup case %+v; want invalid naming the setup exit", c)
		}
	}
}

// A case that outlives the timeout is stopped with its children and reported
// invalid.
func TestACaseThatHangsIsStoppedAtTheTimeout(t *testing.T) {
	root := checkRepo(t, "#!/usr/bin/env bash\nsleep 30 &\nsleep 30\n")
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	old := CaseTimeout
	CaseTimeout = 500 * time.Millisecond
	t.Cleanup(func() { CaseTimeout = old })

	start := time.Now()
	run, _ := Add(root, noCount)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("replay took %s; the timeout did not stop the case", elapsed)
	}
	if run.Verdict != VerdictUnavailable {
		t.Fatalf("verdict %s; want unavailable", run.Verdict)
	}
	for _, c := range run.Cases {
		if c.Outcome != OutcomeInvalid || !strings.Contains(c.Reason, "exceeded") {
			t.Errorf("case %+v; want invalid for the timeout", c)
		}
	}
}

// A case runs in a copy: what the check writes never reaches the repository,
// and a case cannot replace the detector it is testing.
func TestReplayRunsInACopyThatCannotReplaceTheDetector(t *testing.T) {
	root := checkRepo(t, "#!/usr/bin/env bash\ntouch touched-by-check\n"+strings.TrimPrefix(noCountScript, "#!/usr/bin/env bash\n"))
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "touched-by-check")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the check wrote into the repository")
	}

	hijack := goodCase()
	hijack.Files[".steer/checks/no-count.sh"] = "exit 0\n"
	writeCases(t, root, "no-count", hijack, defectCase("literal test count"))
	run, _ := Test(root, "no-count")
	if run.Verdict != VerdictUnavailable || run.Cases[0].Outcome != OutcomeInvalid {
		t.Fatalf("a case overwriting the detector gave %s / %+v; want invalid", run.Verdict, run.Cases[0])
	}
}

// A receipt goes stale when the detector or the cases change, and a later
// failed run does not erase the receipt it follows. A receipt of another binding
// kind under the same id is not the check's receipt.
func TestAReceiptGoesStaleWhenTheDetectorOrCasesChange(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}
	fresh := func() Freshness {
		history, err := History(root)
		if err != nil {
			t.Fatal(err)
		}
		return FreshnessOf(root, noCount, history)
	}
	if f := fresh(); f.State != FreshCurrent || len(f.Changed) != 0 {
		t.Fatalf("after Add: %+v; want current", f)
	}

	writeFile(t, root, ".steer/checks/no-count.sh", noCountScript+"# edited\n")
	if f := fresh(); f.State != FreshStale || strings.Join(f.Changed, ",") != "detector" {
		t.Fatalf("after a detector edit: %+v; want stale on the detector", f)
	}
	writeFile(t, root, ".steer/checks/no-count.sh", noCountScript)

	writeCases(t, root, "no-count", goodCase(), defectCase("literal test"))
	if f := fresh(); f.State != FreshStale || strings.Join(f.Changed, ",") != "cases" {
		t.Fatalf("after a case edit: %+v; want stale on the cases", f)
	}

	writeCases(t, root, "no-count", goodCase(), defectCase("not printed"))
	if run, _ := Test(root, "no-count"); run.Verdict != VerdictFailed {
		t.Fatalf("replay verdict %s; want failed", run.Verdict)
	}
	f := fresh()
	if f.Receipt == nil || f.Receipt.Verdict != VerdictValidated || f.Latest == nil || f.Latest.Verdict != VerdictFailed {
		t.Fatalf("after a failed replay: %+v; want the old receipt kept and the failure as latest", f)
	}

	other := []ValidationRun{{CheckID: "no-count", Kind: KindGoTest, Verdict: VerdictValidated}}
	if f := FreshnessOf(root, noCount, other); f.State != FreshNone || f.Latest != nil {
		t.Errorf("a go-test receipt under the script check's id: %+v; want no receipt", f)
	}
}

// Removing a check drops its declaration and keeps its cases and history.
func TestRemoveKeepsCasesAndHistory(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, _, err := Remove(root, "no-count", ""); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if m, _ := Load(root); len(m.Checks) != 0 {
		t.Fatalf("manifest still declares %+v", m.Checks)
	}
	if _, err := os.Stat(CasesPath(root, "no-count")); err != nil {
		t.Fatalf("cases removed: %v", err)
	}
	if history, _ := History(root); len(history) != 1 {
		t.Fatalf("history %+v; want the run kept", history)
	}
	if _, _, err := Remove(root, "no-count", ""); err == nil {
		t.Fatalf("removing an undeclared check succeeded")
	}
}

// A repository that commits .steer/checks/archive as a symlink cannot make a removal
// write the declaration outside the repository; the check stays declared.
func TestRemoveRefusesALinkedArchive(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(Dir(root), archive.DirName)); err != nil {
		t.Fatal(err)
	}

	if _, _, err := Remove(root, "no-count", ""); err == nil {
		t.Fatal("Remove archived through a linked archive directory")
	}
	if leaked, _ := os.ReadDir(outside); len(leaked) != 0 {
		t.Fatalf("Remove left %d entries outside the repository", len(leaked))
	}
	if m, _ := Load(root); len(m.Checks) != 1 {
		t.Fatalf("manifest declares %+v; a refused archive must leave the check declared", m.Checks)
	}
}

// A manifest linked out of the repository is refused before the archive is
// written, so no entry records a removal of a check that stays declared.
func TestRemoveOfALinkedManifestArchivesNothing(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}
	outside := filepath.Join(t.TempDir(), ManifestName)
	if err := os.Rename(ManifestPath(root), outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, ManifestPath(root)); err != nil {
		t.Fatal(err)
	}

	if _, _, err := Remove(root, "no-count", ""); err == nil {
		t.Fatal("Remove accepted a manifest outside the repository")
	}
	if entries, err := os.ReadDir(filepath.Join(Dir(root), archive.DirName)); err == nil && len(entries) != 0 {
		t.Fatalf("Remove archived %d entries for a check that stays declared", len(entries))
	}
}

// Removing a check archives its declaration with the reason.
func TestRemoveArchivesTheDeclaration(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}

	_, archivePath, err := Remove(root, "no-count", "flaky on CI")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	entries, err := archive.List(Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Dir != archivePath {
		t.Fatalf("archive holds %d entries; Remove named %q", len(entries), archivePath)
	}
	e := entries[0]
	if e.Tier != "check" || e.ID != "no-count" || e.Scope != "project" || e.Reason != "flaky on CI" {
		t.Fatalf("entry = %+v", e.Entry)
	}
	var d Declaration
	if err := json.Unmarshal(e.Manifest, &d); err != nil || d.ID != noCount.ID || d.Script != noCount.Script {
		t.Fatalf("archived declaration = %+v, %v", d, err)
	}
}

// A script check added under a go-test declaration's id replaces it once its
// cases validate, and the go-test declaration is archived first. Another kind of
// declaration under the id still refuses the add, and a new go-test declaration
// is refused.
func TestAddReplacesAGoTestDeclarationOfTheSameID(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	retired := Declaration{ID: "no-count", Kind: KindGoTest, Package: ".", Test: "TestCount"}
	if err := Save(root, Manifest{Version: ManifestVersion, Checks: []Declaration{retired}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}
	m, _ := Load(root)
	if len(m.Checks) != 1 || m.Checks[0].Kind != KindScript || m.Checks[0].Script != noCount.Script {
		t.Fatalf("manifest %+v; want the script binding alone", m.Checks)
	}
	entries, err := archive.List(Dir(root))
	if err != nil || len(entries) != 1 {
		t.Fatalf("archive %+v err %v; want the go-test declaration", entries, err)
	}
	var d Declaration
	if err := json.Unmarshal(entries[0].Manifest, &d); err != nil || d.Kind != KindGoTest || d.Test != "TestCount" {
		t.Fatalf("archived declaration = %+v, %v", d, err)
	}
	if _, err := Add(root, noCount); err == nil || !strings.Contains(err.Error(), "already declared") {
		t.Fatalf("a second Add: %v; want the id refused", err)
	}
	if err := Save(root, Manifest{Version: ManifestVersion, Checks: []Declaration{}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Restore(root, entries[0]); err == nil || !strings.Contains(err.Error(), "steer check add no-count --script") {
		t.Fatalf("Restore of the go-test declaration: %v; want a refusal naming its replacement", err)
	}
	if m, _ := Load(root); len(m.Checks) != 0 {
		t.Fatalf("Restore declared %+v", m.Checks)
	}
	if _, err := Add(root, retired); err == nil || !strings.Contains(err.Error(), "steer check add no-count --script") {
		t.Fatalf("Add of a go-test declaration: %v; want a refusal naming its replacement", err)
	}
	if m, _ := Load(root); len(m.Checks) != 0 {
		t.Fatalf("Add declared %+v", m.Checks)
	}
}

// A restored check replays its cases and is declared again; the entry stays.
func TestRestoreDeclaresAnArchivedCheck(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, _, err := Remove(root, "no-count", "flaky on CI"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	entries, err := archive.List(Dir(root))
	if err != nil || len(entries) != 1 {
		t.Fatalf("archive = %d entries, %v", len(entries), err)
	}

	d, run, err := Restore(root, entries[0])
	if err != nil || run.Verdict != VerdictValidated {
		t.Fatalf("Restore: verdict %s, %v", run.Verdict, err)
	}
	if m, _ := Load(root); len(m.Checks) != 1 || m.Checks[0].Script != d.Script {
		t.Fatalf("manifest declares %+v; want the archived check", m.Checks)
	}
	if kept, _ := archive.List(Dir(root)); len(kept) != 1 {
		t.Fatalf("the archive holds %d entries after a restore; want the entry kept", len(kept))
	}
}

// A restored check whose cases no longer match stays undeclared.
func TestRestoreLeavesACheckThatFailsUndeclared(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, _, err := Remove(root, "no-count", ""); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	writeCases(t, root, "no-count", goodCase(), defectCase("not printed"))
	entries, _ := archive.List(Dir(root))

	if _, _, err := Restore(root, entries[0]); !errors.Is(err, ErrNotValidated) {
		t.Fatalf("Restore = %v; want ErrNotValidated", err)
	}
	if m, _ := Load(root); len(m.Checks) != 0 {
		t.Fatalf("manifest declares %+v; want none", m.Checks)
	}
}

// A failed archive write leaves the check declared.
func TestAFailedArchiveWriteKeepsTheCheck(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if _, err := Add(root, noCount); err != nil {
		t.Fatalf("Add: %v", err)
	}
	locked := filepath.Join(Dir(root), archive.DirName)
	if err := os.Mkdir(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	if _, _, err := Remove(root, "no-count", ""); err == nil {
		t.Fatal("the removal went ahead without an archive")
	}
	if m, _ := Load(root); len(m.Checks) != 1 {
		t.Fatalf("manifest declares %+v; want the check kept", m.Checks)
	}
}

// A case file needs a known-good and a defect case, a diagnostic on each
// defect case, provenance, and exit codes a check can mean.
func TestACaseFileNeedsAKnownGoodAndADefectCase(t *testing.T) {
	good, defect := goodCase(), defectCase("literal")
	if err := (CaseFile{Version: CasesVersion, Cases: []Case{good, defect}}).Validate(); err != nil {
		t.Fatalf("a valid case file was refused: %v", err)
	}
	noDiag := defectCase("")
	noProv := goodCase()
	noProv.Provenance = ""
	unrunnable := defectCase("literal")
	unrunnable.ExitCode = exitCode(127)
	noExit := goodCase()
	noExit.ExitCode = nil
	escaping := goodCase()
	escaping.Files = map[string]string{"../outside": "x"}
	for name, cases := range map[string][]Case{
		"no defect case":      {good},
		"no known-good case":  {defect},
		"no diagnostic":       {good, noDiag},
		"no provenance":       {noProv, defect},
		"exit 127 expected":   {good, unrunnable},
		"exit code missing":   {noExit, defect},
		"escaping file":       {escaping, defect},
		"duplicate case name": {good, good, defect},
	} {
		if err := (CaseFile{Version: CasesVersion, Cases: cases}).Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := (CaseFile{Version: 2, Cases: []Case{good, defect}}).Validate(); err == nil {
		t.Errorf("version 2: accepted")
	}
}
