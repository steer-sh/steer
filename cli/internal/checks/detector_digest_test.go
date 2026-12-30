package checks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func digestOf(t *testing.T, root string, d Declaration) string {
	t.Helper()
	det, err := DetectorOf(root, d)
	if err != nil {
		t.Fatalf("DetectorOf: %v", err)
	}
	return det.Digest
}

func chmodFile(t *testing.T, root, rel string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(filepath.Join(root, filepath.FromSlash(rel)), mode); err != nil {
		t.Fatal(err)
	}
}

func freshnessNow(t *testing.T, root string, d Declaration) Freshness {
	t.Helper()
	history, err := History(root)
	if err != nil {
		t.Fatal(err)
	}
	return FreshnessOf(root, d, history)
}

// A chmod with no byte change selects another interpreter, so it stales the
// receipt, and one replay under the new mode makes the check current again.
func TestAChmodStalesTheReceiptUntilOneReplay(t *testing.T) {
	root := checkRepo(t, noCountScript)
	writeCases(t, root, "no-count", goodCase(), defectCase("literal test count"))
	if run, err := Validate(root, noCount); err != nil || run.Verdict != VerdictValidated {
		t.Fatalf("Validate: verdict %s err %v (%s)", run.Verdict, err, run.Reason)
	}
	if f := freshnessNow(t, root, noCount); f.State != FreshCurrent {
		t.Fatalf("freshness %s with nothing changed; want current", f.State)
	}
	chmodFile(t, root, noCount.Script, 0o755)
	f := freshnessNow(t, root, noCount)
	if f.State != FreshStale || strings.Join(f.Changed, ",") != "detector" {
		t.Fatalf("after chmod: %s %v; want stale on the detector", f.State, f.Changed)
	}
	if run, err := Validate(root, noCount); err != nil || run.Verdict != VerdictValidated {
		t.Fatalf("replay: verdict %s err %v (%s)", run.Verdict, err, run.Reason)
	}
	if f := freshnessNow(t, root, noCount); f.State != FreshCurrent {
		t.Fatalf("freshness %s %v after one replay; want current", f.State, f.Changed)
	}
}

// The digest holds what selects the interpreter and no other permission, so the
// umask a checkout ran under and a mode git does not record move nothing.
func TestTheDigestReadsOnlyTheExecutableBit(t *testing.T) {
	root := checkRepo(t, noCountScript)
	digestAt := func(mode os.FileMode) string {
		t.Helper()
		chmodFile(t, root, noCount.Script, mode)
		return digestOf(t, root, noCount)
	}
	plain, runnable := digestAt(0o644), digestAt(0o755)
	if plain == runnable {
		t.Fatal("the executable bit left the digest unchanged")
	}
	for _, mode := range []os.FileMode{0o600, 0o640, 0o664, 0o666} {
		if digestAt(mode) != plain {
			t.Errorf("mode %o moved the digest of a non-executable detector", mode)
		}
	}
	for _, mode := range []os.FileMode{0o700, 0o750, 0o775, 0o777} {
		if digestAt(mode) != runnable {
			t.Errorf("mode %o moved the digest of an executable detector", mode)
		}
	}
	// runsItself takes any execute bit, so the digest does too.
	if digestAt(0o654) != runnable {
		t.Error("a group execute bit reads as non-executable; runsItself runs that script under its shebang")
	}
}

// The same committed content reads one digest in a main checkout and a linked
// worktree: paths are repository-relative, git writes its own modes, commits
// move nothing, and the order inputs are declared in moves nothing.
func TestOneContentReadsOneDigestAcrossCheckouts(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/svc\n")
	writeFile(t, root, "root_test.go", "package svc\n")
	writeFile(t, root, "tool.sh", "exit 0\n")
	chmodFile(t, root, "tool.sh", 0o775)
	d := Declaration{ID: "all", Kind: KindScript, Script: "tool.sh", Inputs: []string{"root_test.go", "go.mod"}}
	gitIn(t, root, "init", "-q")
	commitAll(t, root, "content")

	main, err := DetectorOf(root, d)
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(t.TempDir(), "linked")
	gitIn(t, root, "worktree", "add", "-q", tree)
	if got := digestOf(t, tree, d); got != main.Digest {
		t.Errorf("linked worktree digest %s; main checkout %s", got, main.Digest)
	}
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "moves .git only")
	if got := digestOf(t, root, d); got != main.Digest {
		t.Errorf("a commit moved the digest through .git: %s; was %s", got, main.Digest)
	}

	shuffled := d
	shuffled.Inputs = []string{"go.mod", "root_test.go"}
	for i := 0; i < 32; i++ {
		if got := digestOf(t, root, shuffled); got != main.Digest {
			t.Fatalf("read %d digest %s; want %s", i, got, main.Digest)
		}
	}
}
