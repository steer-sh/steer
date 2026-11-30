package beforepr

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/builtinguard"
	"github.com/steer-sh/steer-cli/internal/builtinguard/guardtest"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

var claudeOnly = []harness.Registrar{claude.Registrar{}}

// fakeSteer is a stable executable that records its arguments and answers as the
// test's mode file says: with the reply file, a non-zero exit, or a hang.
const fakeSteer = `#!/bin/sh
printf '%s\n' "$@" > "$HOME/covered-args"
case "$(cat "$HOME/covered-mode" 2>/dev/null)" in
  hang) exec sleep 10 ;;
  fail) exit 1 ;;
esac
cat "$HOME/covered-reply"
`

const (
	needed  = `{"needed":true,"reason":"not-covered","repo":"/work/my repo","base_ref":"develop","commits":3}`
	covered = `{"needed":false,"reason":"ruled","base_ref":"develop","commits":3}`
	belowIt = `{"needed":false,"reason":"below-min-commits","base_ref":"develop","commits":1}`
	offIt   = `{"needed":false,"reason":"off"}`
)

// gateHome is a home with the gate installed in its global store and registered
// in Claude Code, the fake stable executable in place, and a repository whose
// checked-out branch is feature.
type gateHome struct {
	t          *testing.T
	home, repo string
}

func setupGate(t *testing.T) gateHome {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := gateHome{t: t, home: filepath.Join(root, "home"), repo: filepath.Join(root, "repo")}
	for _, dir := range []string{filepath.Join(g.home, ".claude"), filepath.Join(g.home, ".steer", "bin"), g.repo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	testhome.Set(t, g.home)
	t.Setenv("CODEX_HOME", filepath.Join(g.home, ".codex"))
	g.git("init", "-q", "-b", "feature")
	g.git("remote", "add", "origin", "https://github.com/o/r.git")
	t.Chdir(g.repo)
	if change, err := Guard.Reconcile(true, claudeOnly, builtinguard.Options{Unverified: true}); err != nil || change != builtinguard.Installed {
		t.Fatalf("install: change %q, err %v", change, err)
	}
	g.write(filepath.Join(".steer", "bin", "steer"), fakeSteer, 0o755)
	return g
}

func (g gateHome) git(args ...string) {
	g.t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", g.repo}, args...)...).CombinedOutput(); err != nil {
		g.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (g gateHome) write(rel, content string, mode os.FileMode) {
	g.t.Helper()
	if err := os.WriteFile(filepath.Join(g.home, rel), []byte(content), mode); err != nil {
		g.t.Fatal(err)
	}
}

// answer sets what the fake executable does next: "reply" prints reply, "fail"
// exits 1, "hang" outlasts the guard's timeout.
func (g gateHome) answer(mode, reply string) {
	g.t.Helper()
	g.write("covered-mode", mode, 0o644)
	g.write("covered-reply", reply, 0o644)
	_ = os.Remove(filepath.Join(g.home, "covered-args"))
}

// args are the arguments the fake executable last ran with, or nil when it did not run.
func (g gateHome) args() []string {
	data, err := os.ReadFile(filepath.Join(g.home, "covered-args"))
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

func (g gateHome) bash(command string) string {
	g.t.Helper()
	return guardtest.Fire(g.t, g.repo, "Bash", map[string]any{"command": command})
}

// The gate denies gh pr create, on every attempt, only when steer review covered
// answers that HEAD needs a review, forwarding the pull request's base; its reason
// sends the agent to the steer-review skill in the repository the query read, and its footer names the off command
// as the user's and offers no contest.
func TestTheGateDeniesOnlyANeededReviewAndForwardsTheBase(t *testing.T) {
	g := setupGate(t)
	g.answer("reply", needed)
	for _, command := range []string{
		"gh pr create --base develop --title x",
		"gh pr create -B develop --fill",
		"gh pr create --base=develop",
		"git push -u origin feature && GH_TOKEN=t gh pr new -Bdevelop",
		"git push -u origin feature\ngh pr create --base develop",
		"{ git push; gh pr create --base develop; }",
		"gh pr create \\\n  --base develop \\\n  --title 'a b'",
		"gh pr create --base=deve\\\nlop",
		"cat > x <<'EOF'\nends in \\\nEOF\ngh pr create --base develop",
		"cat > body.md <<EOF\ntext\nEOF\ngh pr create --base develop -F body.md",
		"gh pr create --title t --body \"one\ngh pr create --base main\n\" --base develop",
		"gh pr create --body 'it is\n(done)' --base develop",
		"gh pr create --body \"$(cat <<'EOF'\nit's \"done\" (really)\nEOF\n)\" --base develop",
		"# open the PR, don't push\ngh pr create --base develop",
		"gh pr create -F - <<EOF \\\n  --base develop\nbody\nEOF",
		"gh pr create --body \"$(printf \"%s\" hi)\nmore\" --base develop",
		"url=\"$(\ngh pr create --base develop\n)\"",
		"echo $(echo ready\ngh pr create --base develop\n)",
		"echo \"$(printf x)$(gh pr create --base develop)\"; cd /tmp",
	} {
		for attempt := 1; attempt <= 2; attempt++ {
			reason := g.bash(command)
			if !strings.Contains(reason, "3 commits since develop") || !strings.Contains(reason, "steer-review skill in repository /work/my repo") ||
				!strings.Contains(reason, "steer -C '/work/my repo' review branch --base develop") ||
				!strings.Contains(reason, "run gh pr create again") {
				t.Fatalf("%s, attempt %d: reason %q", command, attempt, reason)
			}
			own, footer, _ := strings.Cut(reason, "— steer hook:")
			if strings.Contains(own, "config set") || !strings.Contains(footer, "config set branch_reviewer.before_pr off") ||
				strings.Contains(footer, "contest") || strings.Contains(footer, "firing:") {
				t.Fatalf("%s: the reason names the setting, or the footer offers a contest or no off command: %q", command, reason)
			}
		}
		want := []string{"-C", g.repo, "review", "covered", "--json", "--base", "develop"}
		if got := g.args(); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s ran steer %q, want %q", command, got, want)
		}
	}
	g.bash("gh pr create")
	if got := g.args(); len(got) != 5 || got[len(got)-1] != "--json" {
		t.Errorf("gh pr create with no base ran steer %q, want no --base", got)
	}
	g.bash("cd sub && gh pr create")
	if got := g.args(); len(got) < 2 || got[1] != filepath.Join(g.repo, "sub") {
		t.Errorf("gh pr create after cd ran steer %q, want -C %s", got, filepath.Join(g.repo, "sub"))
	}
	g.git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "base")
	g.git("update-ref", "refs/remotes/origin/develop", "HEAD")
	g.bash("gh pr create --base develop")
	if got := g.args(); len(got) != 7 || got[6] != "origin/develop" {
		t.Errorf("a base origin tracks ran steer %q, want --base origin/develop", got)
	}
	g.git("config", "branch.feature.gh-merge-base", "develop")
	g.bash("gh pr create")
	if got := g.args(); len(got) != 7 || got[6] != "origin/develop" {
		t.Errorf("a branch whose gh-merge-base is develop ran steer %q, want --base origin/develop", got)
	}
	mcp := map[string]any{"owner": "o", "repo": "r", "base": "develop", "head": "feature", "title": "x"}
	if reason := guardtest.Fire(t, g.repo, "mcp__github__create_pull_request", mcp); !strings.Contains(reason, "steer-review skill") {
		t.Errorf("an MCP pull request of the checked-out branch was allowed: %q", reason)
	}
}

// Each answer that leaves HEAD needing no review allows, as does every way the
// gate cannot get an answer and every pull request that is not this branch's.
func TestTheGateFailsOpen(t *testing.T) {
	g := setupGate(t)
	cases := []struct {
		name, mode, reply, command string
		runs                       bool
	}{
		{"off", "reply", offIt, "gh pr create", true},
		{"covered", "reply", covered, "gh pr create", true},
		{"below the minimum", "reply", belowIt, "gh pr create", true},
		{"non-zero exit", "fail", needed, "gh pr create", true},
		{"not JSON", "reply", "needed", "gh pr create", true},
		{"timeout", "hang", needed, "gh pr create", true},
		{"another repository", "reply", needed, "gh pr create -R other/repo --base develop", false},
		{"another repository, long flag", "reply", needed, "gh pr create --repo=other/repo", false},
		{"GH_REPO", "reply", needed, "GH_REPO=other/repo gh pr create", false},
		{"another head", "reply", needed, "gh pr create --head elsewhere", false},
		{"dry run", "reply", needed, "gh pr create --dry-run", false},
		{"another gh command", "reply", needed, "gh pr view && echo gh pr create", false},
		{"an unread directory", "reply", needed, "cd - && gh pr create", false},
		{"a cd in a subshell", "reply", needed, "(cd other && git status); gh pr create", false},
		{"a quoted separator", "reply", needed, "echo ';' gh pr create", false},
		{"a fork's head", "reply", needed, "gh pr create --head fork:feature", false},
		{"after popd", "reply", needed, "pushd other; popd; gh pr create", false},
		{"a here-document", "reply", needed, "cat > notes.md <<'EOF'\ngh pr create\nEOF", false},
		{"an exported GH_REPO", "reply", needed, "export GH_REPO=other/repo; gh pr create", false},
		{"a quoted body line", "reply", needed, "gh pr create -R other/repo --body \"notes\ngh pr create\n\"", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g.answer(c.mode, c.reply)
			if reason := g.bash(c.command); reason != "" {
				t.Errorf("%s denied: %q", c.command, reason)
			}
			if ran := g.args() != nil; ran != c.runs {
				t.Errorf("%s: steer review covered ran = %v, want %v", c.command, ran, c.runs)
			}
		})
	}
	g.answer("reply", needed)
	t.Setenv("GH_REPO", "other/repo")
	if reason := g.bash("gh pr create"); reason != "" {
		t.Errorf("with GH_REPO in the environment the gate denied: %q", reason)
	}
	os.Unsetenv("GH_REPO")
	if reason := g.bash("gh pr create --head feature"); reason == "" {
		t.Error("a pull request naming the checked-out branch as its head was allowed")
	}
	for _, other := range []map[string]any{
		{"owner": "o", "repo": "r", "base": "develop", "head": "o:elsewhere"},
		{"owner": "x", "repo": "r", "base": "develop", "head": "feature"},
		{"owner": "o", "repo": "r", "base": "develop", "head": "fork:feature"},
	} {
		if reason := guardtest.Fire(t, g.repo, "mcp__github__create_pull_request", other); reason != "" {
			t.Errorf("an MCP pull request %v of another repository or branch was denied: %q", other, reason)
		}
	}
	if err := os.Remove(filepath.Join(g.home, ".steer", "bin", "steer")); err != nil {
		t.Fatal(err)
	}
	if reason := g.bash("gh pr create"); reason != "" {
		t.Errorf("with no stable executable the gate denied: %q", reason)
	}
}

// Turning the setting off removes the gate from the store unarchived, after which
// the master lets gh pr create through whatever the covered query would answer.
func TestReconcileRemovesTheGateWhenOff(t *testing.T) {
	g := setupGate(t)
	g.answer("reply", needed)
	if change, err := Guard.Reconcile(true, claudeOnly, builtinguard.Options{Unverified: true}); err != nil || change != builtinguard.Unchanged {
		t.Fatalf("second pass: change %q, err %v", change, err)
	}
	if change, err := Guard.Reconcile(false, claudeOnly, builtinguard.Options{Unverified: true}); err != nil || change != builtinguard.Removed {
		t.Fatalf("off: change %q, err %v", change, err)
	}
	if state, err := Guard.StoreState(claude.GlobalScope); err != nil || state != builtinguard.StoreAbsent {
		t.Fatalf("store after off = %s (%v)", state, err)
	}
	if _, err := os.Stat(filepath.Join(g.home, ".steer", "hooks", Guard.FileName())); !os.IsNotExist(err) {
		t.Fatalf("the guard file is still in the store: %v", err)
	}
	if master, err := claude.GetMasterHookPath(claude.GlobalScope); err == nil {
		if _, statErr := os.Stat(master); statErr == nil && g.bash("gh pr create") != "" {
			t.Fatal("the master denied a pull request with the gate off")
		}
	}
}
