package beforepr

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/branchreview"
	"github.com/steer-sh/steer-cli/internal/builtinguard"
	"github.com/steer-sh/steer-cli/internal/builtinguard/guardtest"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/testhome"
)

var claudeOnly = []harness.Registrar{claude.Registrar{}}

var (
	needed  = branchreview.Coverage{Needed: true, Reason: branchreview.CoverMissing, Repo: "/work/my repo", BaseRef: "develop", Commits: 3}
	covered = branchreview.Coverage{Reason: branchreview.CoverRuled, BaseRef: "develop", Commits: 3}
	belowIt = branchreview.Coverage{Reason: branchreview.CoverBelowMin, BaseRef: "develop", Commits: 1}
	offIt   = branchreview.Coverage{Reason: branchreview.CoverOff}
)

// branchRepo is a repository whose checked-out branch is feature and whose origin
// is o/r.
func branchRepo(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-q", "-b", "feature")
	runGit(t, repo, "remote", "add", "origin", "https://github.com/o/r.git")
	return repo
}

func runGit(t *testing.T, repo string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// asked is one covered query Decide made.
type asked struct{ dir, base string }

// decide runs Decide on one tool call from repo against a covered query that
// answers answer (or err), and returns the reason it denies with ("" to allow)
// and the queries it made.
func decide(t *testing.T, repo, toolName string, input map[string]any, answer branchreview.Coverage, err error) (string, []asked) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"tool_name": toolName, "tool_input": input, "cwd": repo})
	var queries []asked
	reply := Decide(payload, func(dir, base string) (branchreview.Coverage, error) {
		queries = append(queries, asked{dir, base})
		return answer, err
	})
	if reply == nil {
		return "", queries
	}
	var r struct {
		Decision   string `json:"decision"`
		Continue   bool   `json:"continue"`
		StopReason string `json:"stopReason"`
	}
	if jsonErr := json.Unmarshal(reply, &r); jsonErr != nil || r.Decision != "block" || !r.Continue {
		t.Fatalf("reply %s is not a block", reply)
	}
	return r.StopReason, queries
}

func bash(command string) map[string]any { return map[string]any{"command": command} }

// Decide denies each way of running gh pr create when the covered query answers
// that HEAD needs a review, forwarding the pull request's base from the directory
// the command leaves the shell in; its reason sends the agent to the steer-review
// skill in the repository the query read, and never names the setting.
func TestDecideDeniesANeededReviewAndForwardsTheBase(t *testing.T) {
	repo := branchRepo(t)
	sub := filepath.Join(repo, "sub")
	for _, c := range []struct{ command, dir string }{
		{"gh pr create --base develop --title x", repo},
		{"gh pr create -B develop --fill", repo},
		{"gh pr create --base=develop", repo},
		{"git push -u origin feature && GH_TOKEN=t gh pr new -Bdevelop", repo},
		{"git push -u origin feature\ngh pr create --base develop", repo},
		{"{ git push; gh pr create --base develop; }", repo},
		{"gh pr create \\\n  --base develop \\\n  --title 'a b'", repo},
		{"gh pr create --base=deve\\\nlop", repo},
		{"gh pr cre\\\nate --base develop", repo},
		{"gh p'r' \"create\" --base develop", repo},
		{"cat > x <<'EOF'\nends in \\\nEOF\ngh pr create --base develop", repo},
		{"cat > body.md <<EOF\ntext\nEOF\ngh pr create --base develop -F body.md", repo},
		{"gh pr create --title t --body \"one\ngh pr create --base main\n\" --base develop", repo},
		{"gh pr create --body 'it is\n(done)' --base develop", repo},
		{"gh pr create --body \"$(cat <<'EOF'\nit's \"done\" (really)\nEOF\n)\" --base develop", repo},
		{"gh pr create --body=\"$(git log -1 --format=%B)\" --base develop", repo},
		{"# open the PR, don't push\ngh pr create --base develop", repo},
		{"gh pr create --base develop # --dry-run", repo},
		{`gh pr create --title "say \"hi\" --dry-run" --base develop`, repo},
		{"gh pr create -F - <<EOF \\\n  --base develop\nbody\nEOF", repo},
		{"gh pr create --body \"$(printf \"%s\" hi)\nmore\" --base develop", repo},
		{"url=\"$(\ngh pr create --base develop\n)\"", repo},
		{"echo $(echo ready\ngh pr create --base develop\n)", repo},
		{"echo \"$(printf x)$(gh pr create --base develop)\"; cd /tmp", repo},
		{"(cd other && git status); gh pr create --base develop", repo},
		{"cd sub && url=\"$(gh pr create --base develop --title x)\"", sub},
		{"pushd sub >/dev/null && gh pr create --base develop", sub},
		{"env GH_TOKEN=t gh pr create --base develop", repo},
	} {
		reason, queries := decide(t, repo, "Bash", bash(c.command), needed, nil)
		if !strings.Contains(reason, "3 commits since develop") || !strings.Contains(reason, "steer-review skill in repository /work/my repo") ||
			!strings.Contains(reason, "steer -C '/work/my repo' review branch --base develop") ||
			!strings.Contains(reason, "run gh pr create again") || strings.Contains(reason, "config set") {
			t.Errorf("%s: reason %q", c.command, reason)
		}
		if len(queries) != 1 || queries[0] != (asked{c.dir, "develop"}) {
			t.Errorf("%s asked %v, want one query of %s against develop", c.command, queries, c.dir)
		}
	}
	if _, queries := decide(t, repo, "Bash", bash("gh pr create"), needed, nil); len(queries) != 1 || queries[0].base != "" {
		t.Errorf("gh pr create with no base asked %v, want no base", queries)
	}
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "base")
	runGit(t, repo, "update-ref", "refs/remotes/origin/develop", "HEAD")
	if _, queries := decide(t, repo, "Bash", bash("gh pr create --base develop"), needed, nil); len(queries) != 1 || queries[0].base != "origin/develop" {
		t.Errorf("a base origin tracks asked %v, want origin/develop", queries)
	}
	runGit(t, repo, "config", "branch.feature.gh-merge-base", "develop")
	if _, queries := decide(t, repo, "Bash", bash("gh pr create"), needed, nil); len(queries) != 1 || queries[0].base != "origin/develop" {
		t.Errorf("a branch whose gh-merge-base is develop asked %v, want origin/develop", queries)
	}
	mcp := map[string]any{"owner": "o", "repo": "r", "base": "develop", "head": "feature", "title": "x"}
	if reason, _ := decide(t, repo, "mcp__github__create_pull_request", mcp, needed, nil); !strings.Contains(reason, "steer-review skill") {
		t.Errorf("an MCP pull request of the checked-out branch was allowed: %q", reason)
	}
	if reason, _ := decide(t, repo, "Bash", bash("gh pr create --head feature"), needed, nil); reason == "" {
		t.Error("a pull request naming the checked-out branch as its head was allowed")
	}
}

// Each answer that leaves HEAD needing no review allows, as does a failed query,
// every pull request that is not this branch's, and every call whose directory or
// flags the gate cannot read; only the first three ask the query.
func TestDecideFailsOpen(t *testing.T) {
	repo := branchRepo(t)
	queryFailed := errors.New("no answer")
	cases := []struct {
		name, command string
		answer        branchreview.Coverage
		err           error
		asks          bool
	}{
		{"off", "gh pr create", offIt, nil, true},
		{"covered", "gh pr create", covered, nil, true},
		{"below the minimum", "gh pr create", belowIt, nil, true},
		{"a failed query", "gh pr create", needed, queryFailed, true},
		{"another repository", "gh pr create -R other/repo --base develop", needed, nil, false},
		{"another repository, long flag", "gh pr create --repo=other/repo", needed, nil, false},
		{"GH_REPO", "GH_REPO=other/repo gh pr create", needed, nil, false},
		{"GH_REPO through env", "env GH_REPO=other/repo gh pr create", needed, nil, false},
		{"an exported GH_REPO", "export GH_REPO=other/repo; gh pr create", needed, nil, false},
		{"another head", "gh pr create --head elsewhere", needed, nil, false},
		{"a fork's head", "gh pr create --head fork:feature", needed, nil, false},
		{"dry run", "gh pr create --dry-run", needed, nil, false},
		{"another gh command", "gh pr view && echo gh pr create", needed, nil, false},
		{"an unread directory", "cd - && gh pr create", needed, nil, false},
		{"after popd", "pushd other; popd; gh pr create", needed, nil, false},
		{"a quoted separator", "echo ';' gh pr create", needed, nil, false},
		{"a here-document", "cat > notes.md <<'EOF'\ngh pr create\nEOF", needed, nil, false},
		{"a quoted body line", "gh pr create -R other/repo --body \"notes\ngh pr create\n\"", needed, nil, false},
		{"a base that needs expansion", `gh pr create --base "$BASE"`, needed, nil, false},
		{"a flag word that needs expansion", "gh pr create $FLAGS", needed, nil, false},
		{"a split flag value", "gh pr create --body=$FLAGS", needed, nil, false},
		{"a split value of a flag", "gh pr create --body $FLAGS", needed, nil, false},
		{"a command that does not parse", "gh pr create --base develop 'open", needed, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason, queries := decide(t, repo, "Bash", bash(c.command), c.answer, c.err)
			if reason != "" {
				t.Errorf("%s denied: %q", c.command, reason)
			}
			if asked := len(queries) > 0; asked != c.asks {
				t.Errorf("%s: asked the covered query = %v, want %v", c.command, asked, c.asks)
			}
		})
	}
	t.Setenv("GH_REPO", "other/repo")
	if reason, _ := decide(t, repo, "Bash", bash("gh pr create"), needed, nil); reason != "" {
		t.Errorf("with GH_REPO in the environment the gate denied: %q", reason)
	}
	for _, other := range []map[string]any{
		{"owner": "o", "repo": "r", "base": "develop", "head": "o:elsewhere"},
		{"owner": "x", "repo": "r", "base": "develop", "head": "feature"},
		{"owner": "o", "repo": "r", "base": "develop", "head": "fork:feature"},
		{"owner": "o", "repo": "r", "base": "develop"},
	} {
		if reason, _ := decide(t, repo, "mcp__github__create_pull_request", other, needed, nil); reason != "" {
			t.Errorf("an MCP pull request %v of another repository or branch was denied: %q", other, reason)
		}
	}
}

// fakeSteer is a stable executable that records its arguments and stdin and
// answers as the test's mode file says: with the reply file, a non-zero exit, or
// a hang.
const fakeSteer = `#!/bin/sh
printf '%s\n' "$@" > "$HOME/steer-args"
cat > "$HOME/steer-stdin"
case "$(cat "$HOME/steer-mode" 2>/dev/null)" in
  hang) exec sleep 10 ;;
  fail) exit 1 ;;
esac
cat "$HOME/steer-reply"
`

const heldReply = `{"decision":"block","continue":true,"stopReason":"held: run the steer-review skill"}`

// gateHome is a home with the gate installed in its global store and registered
// in Claude Code, the fake stable executable in place, and a repository.
type gateHome struct {
	t          *testing.T
	home, repo string
}

func setupGate(t *testing.T) gateHome {
	t.Helper()
	repo := branchRepo(t)
	g := gateHome{t: t, home: filepath.Join(filepath.Dir(repo), "home"), repo: repo}
	for _, dir := range []string{filepath.Join(g.home, ".claude"), filepath.Join(g.home, ".steer", "bin")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	testhome.Set(t, g.home)
	t.Setenv("CODEX_HOME", filepath.Join(g.home, ".codex"))
	t.Chdir(g.repo)
	if change, err := Guard.Reconcile(true, claudeOnly, builtinguard.Options{Unverified: true}); err != nil || change != builtinguard.Installed {
		t.Fatalf("install: change %q, err %v", change, err)
	}
	g.write(filepath.Join(".steer", "bin", "steer"), fakeSteer, 0o755)
	return g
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
	g.write("steer-mode", mode, 0o644)
	g.write("steer-reply", reply, 0o644)
	_ = os.Remove(filepath.Join(g.home, "steer-args"))
}

// ran returns the arguments and stdin the fake executable last ran with; ok is
// false when it did not run.
func (g gateHome) ran() (args, stdin string, ok bool) {
	data, err := os.ReadFile(filepath.Join(g.home, "steer-args"))
	if err != nil {
		return "", "", false
	}
	in, _ := os.ReadFile(filepath.Join(g.home, "steer-stdin"))
	return strings.TrimRight(string(data), "\n"), string(in), true
}

// The guard sends a call that may open a pull request to steer review before-pr
// with the payload on stdin and passes its block reply on, whose footer names the
// off command as the user's and offers no contest. It starts no steer for any
// other call, and allows whenever the executable gives no block reply.
func TestTheGuardAsksSteerAndFailsOpen(t *testing.T) {
	g := setupGate(t)
	g.answer("reply", heldReply)
	for attempt := 1; attempt <= 2; attempt++ {
		reason := guardtest.Fire(t, g.repo, "Bash", bash("gh pr create --base develop"))
		own, footer, _ := strings.Cut(reason, "— steer hook:")
		if !strings.Contains(own, "held: run the steer-review skill") ||
			!strings.Contains(footer, "config set branch_reviewer.before_pr off") ||
			strings.Contains(footer, "contest") || strings.Contains(footer, "firing:") {
			t.Fatalf("attempt %d: reason %q", attempt, reason)
		}
	}
	args, stdin, ok := g.ran()
	if !ok || args != "review\nbefore-pr" || !strings.Contains(stdin, "gh pr create --base develop") {
		t.Errorf("steer ran %v with args %q and stdin %q", ok, args, stdin)
	}
	g.answer("reply", heldReply)
	if reason := guardtest.Fire(t, g.repo, "mcp__github__create_pull_request", map[string]any{"head": "feature"}); reason == "" {
		t.Error("an MCP create_pull_request call was not sent to steer")
	}
	for _, command := range []string{"gh pr cre\\\nate", "gh p'r' \"new\"", `g\h pr create`, "g$'h' pr create"} {
		if reason := guardtest.Fire(t, g.repo, "Bash", bash(command)); reason == "" {
			t.Errorf("%q, which the shell reads as gh pr create, was not sent to steer", command)
		}
	}
	g.answer("reply", heldReply)
	for _, command := range []string{"git status", "gh pr view", "echo create a new pr"} {
		if reason := guardtest.Fire(t, g.repo, "Bash", bash(command)); reason != "" {
			t.Errorf("%s denied: %q", command, reason)
		}
	}
	if _, _, ok := g.ran(); ok {
		t.Error("a command without gh, pr and create or new started steer")
	}
	for _, c := range []struct{ mode, reply string }{
		{"reply", ""}, {"reply", "needed"}, {"reply", `{"decision":"allow"}`}, {"fail", heldReply}, {"hang", heldReply},
	} {
		g.answer(c.mode, c.reply)
		if reason := guardtest.Fire(t, g.repo, "Bash", bash("gh pr create")); reason != "" {
			t.Errorf("mode %s, reply %q denied: %q", c.mode, c.reply, reason)
		}
	}
	if err := os.Remove(filepath.Join(g.home, ".steer", "bin", "steer")); err != nil {
		t.Fatal(err)
	}
	if reason := guardtest.Fire(t, g.repo, "Bash", bash("gh pr create")); reason != "" {
		t.Errorf("with no stable executable the gate denied: %q", reason)
	}
}

// Turning the setting off removes the gate from the store unarchived, after which
// the master lets gh pr create through whatever steer would answer.
func TestReconcileRemovesTheGateWhenOff(t *testing.T) {
	g := setupGate(t)
	g.answer("reply", heldReply)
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
		if _, statErr := os.Stat(master); statErr == nil && guardtest.Fire(t, g.repo, "Bash", bash("gh pr create")) != "" {
			t.Fatal("the master denied a pull request with the gate off")
		}
	}
}
