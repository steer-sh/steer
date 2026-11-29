package cmd

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/checks"
)

// The retired `steer check go-test` runs plain go test with its arguments and
// exit status after a notice, and fails without running go while the manifest
// declares a go-test check; `check add --go-package` and `check test` of a
// go-test declaration refuse with the script replacement.
func TestRetiredGoTestCommandsNameTheScriptReplacement(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("the fake go needs bash")
	}
	fakeHomes(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fakeDir := t.TempDir()
	calls := filepath.Join(fakeDir, "calls")
	writeRepoFile(t, fakeDir, "go", "#!/usr/bin/env bash\necho \"$*\" > "+calls+"\nexit 3\n")
	if err := os.Chmod(filepath.Join(fakeDir, "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(cliUnderTestEnv, "1")

	for _, tc := range []struct {
		name     string
		declared []checks.Declaration
		args     []string
		exit     int
		goCall   string
		stderr   []string
	}{
		{"go test runs", nil, []string{"check", "go-test", "--", "-race", "./..."}, 3, "test -race ./...\n",
			[]string{checks.GoTestShimNotice}},
		{"a go-test declaration fails the run", []checks.Declaration{{ID: "suite", Kind: checks.KindGoTest, Package: ".", Test: "TestX"}},
			[]string{"check", "go-test", "--", "./..."}, 1, "", []string{checks.GoTestShimNotice, "suite", checks.GoTestRebind}},
		{"add refuses a go-test binding", nil, []string{"check", "add", "suite", "--go-package", ".", "--go-test", "TestX"}, 1, "",
			[]string{"steer check add suite --script"}},
		{"exec --all fails while a go-test declaration remains", []checks.Declaration{{ID: "suite", Kind: checks.KindGoTest, Package: ".", Test: "TestX"}},
			[]string{"check", "exec", "--all"}, 1, "", []string{"suite", "steer check add suite --script"}},
		{"test refuses a go-test declaration", []checks.Declaration{{ID: "suite", Kind: checks.KindGoTest, Package: ".", Test: "TestX"}},
			[]string{"check", "test", "suite"}, 1, "", []string{"steer check add suite --script"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			os.Remove(calls)
			root := t.TempDir()
			if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			if err := checks.Save(root, checks.Manifest{Version: checks.ManifestVersion, Checks: tc.declared}); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, tc.args...)
			cmd.Dir = root
			var stderr strings.Builder
			cmd.Stderr = &stderr
			err := cmd.Run()
			code := 0
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.exit {
				t.Errorf("exit %d; want %d (stderr %q)", code, tc.exit, stderr.String())
			}
			for _, want := range tc.stderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
				}
			}
			logged, _ := os.ReadFile(calls)
			if string(logged) != tc.goCall {
				t.Errorf("go called with %q; want %q", logged, tc.goCall)
			}
		})
	}
}
