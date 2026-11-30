package beforepr

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/steer-sh/steer-cli/internal/branchreview"
	"github.com/steer-sh/steer-cli/internal/gate"
	"github.com/steer-sh/steer-cli/internal/shellsyntax"
	"github.com/steer-sh/steer-cli/internal/shellword"
)

// gitTimeout bounds each git call the gate makes; the guard bounds the whole answer.
const gitTimeout = 3 * time.Second

// Request is one pull request a tool call opens, as the gate reads it.
type Request struct {
	// Base is the base branch the request names, or "" for gh's default.
	Base string
	// Elsewhere is set when the request names another repository: -R/--repo,
	// GH_REPO, a fork's owner:branch head.
	Elsewhere bool
	// Head is the head branch the request names, when HasHead.
	Head    string
	HasHead bool
	DryRun  bool
	// Dir is the directory the request runs in, or "" when the command does not
	// say which.
	Dir string
	// MCP marks a GitHub MCP call, whose repository is Owner/Name.
	MCP         bool
	Owner, Name string
}

// Covered answers whether HEAD of the repository at dir needs a branch review
// against base.
type Covered func(dir, base string) (branchreview.Coverage, error)

// Decide reads one PreToolUse payload and returns the block reply to print when a
// pull request it opens for the checked-out branch needs a branch review, or nil
// to allow it. Every failure to read the call or the answer allows it.
func Decide(payload []byte, covered Covered) []byte {
	var data struct {
		ToolName  string          `json:"tool_name"`
		ToolInput json.RawMessage `json:"tool_input"`
		CWD       string          `json:"cwd"`
	}
	if json.Unmarshal(payload, &data) != nil {
		return nil
	}
	cwd := data.CWD
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return nil
		}
	}
	var requests []Request
	if data.ToolName == "Bash" {
		var input struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(data.ToolInput, &input) != nil {
			return nil
		}
		requests = BashRequests(input.Command, cwd, os.Getenv("GH_REPO") != "")
	} else {
		var input map[string]any
		if json.Unmarshal(data.ToolInput, &input) != nil {
			return nil
		}
		if r, ok := MCPRequest(data.ToolName, input, cwd); ok {
			requests = []Request{r}
		}
	}
	for _, r := range requests {
		if !r.forThisBranch() {
			continue
		}
		c, err := covered(r.Dir, remoteBase(r.Dir, r.Base))
		if err != nil || !c.Needed {
			continue
		}
		reply, err := json.Marshal(map[string]any{"decision": "block", "continue": true, "stopReason": BlockReason(c)})
		if err != nil {
			return nil
		}
		return reply
	}
	return nil
}

// commandPrefixes are words that run the command after them.
var commandPrefixes = map[string]bool{"sudo": true, "command": true, "env": true, "nohup": true,
	"time": true, "exec": true, "builtin": true}

// gh pr create's flags that name another repository or branch, each long form
// beside its shorthand.
var (
	baseFlags = []string{"--base", "-B"}
	repoFlags = []string{"--repo", "-R"}
	headFlags = []string{"--head", "-H"}
)

// valueFlags are gh pr create's other value-taking flags, so a value is not read
// as a flag.
var valueFlags = map[string]bool{
	"--assignee": true, "-a": true, "--body": true, "-b": true, "--body-file": true, "-F": true,
	"--label": true, "-l": true, "--milestone": true, "-m": true, "--project": true, "-p": true,
	"--recover": true, "--reviewer": true, "-r": true, "--template": true, "-T": true,
	"--title": true, "-t": true,
}

// BashRequests returns each gh pr create (or gh pr new) the command runs, with the
// directory it runs in when its cd and pushd calls let the gate read it from cwd.
// envRepo says GH_REPO is set in the environment the command starts in. A command
// that does not parse, and a call whose flags need expansion to read, open none.
func BashRequests(command, cwd string, envRepo bool) []Request {
	p, err := shellsyntax.Parse(command)
	if err != nil {
		return nil
	}
	var out []Request
	for i, call := range p.Calls {
		args, prefixRepo, ok := prCreateArgs(call.Args)
		if !ok {
			continue
		}
		r, ok := readFlags(args)
		if !ok {
			continue
		}
		if envRepo || prefixRepo || p.Sets(i, "GH_REPO") || (r.HasHead && strings.Contains(r.Head, ":")) {
			r.Elsewhere = true
		}
		if dir, ok := p.WorkDir(i, cwd); ok {
			r.Dir = dir
		}
		out = append(out, r)
	}
	return out
}

// prCreateArgs returns the words after gh pr create in args, past any command
// prefix, and whether a prefix's assignment (env GH_REPO=x) names a repository.
func prCreateArgs(args []shellsyntax.Word) (rest []shellsyntax.Word, repo, ok bool) {
	for len(args) > 0 && commandPrefixes[args[0].Base()] {
		args = args[1:]
		for len(args) > 0 && (strings.HasPrefix(args[0].Value, "-") || strings.Contains(args[0].Value, "=")) {
			repo = repo || strings.HasPrefix(args[0].Value, "GH_REPO=")
			args = args[1:]
		}
	}
	if len(args) < 3 || args[0].Base() != "gh" || !args[1].Static || args[1].Value != "pr" ||
		!args[2].Static || (args[2].Value != "create" && args[2].Value != "new") {
		return nil, false, false
	}
	return args[3:], repo, true
}

// readFlags reads gh pr create's words; ok is false when a word that may be a
// flag, or the value of a flag the gate reads, needs expansion.
func readFlags(words []shellsyntax.Word) (r Request, ok bool) {
	for i := 0; i < len(words); i++ {
		word, known := shellsyntax.FixedValue(words[i])
		if !known {
			if !skipsDynamicValue(words[i]) {
				return Request{}, false
			}
			continue
		}
		if word == "--" {
			break
		}
		if word == "--dry-run" {
			r.DryRun = true
			continue
		}
		if _, next, matched := flagValue(words, i, word, repoFlags); matched {
			r.Elsewhere = true
			i = next
			continue
		}
		read := false
		for _, flag := range []struct {
			names []string
			set   func(string)
		}{
			{baseFlags, func(v string) { r.Base = v }},
			{headFlags, func(v string) { r.Head, r.HasHead = v, true }},
		} {
			value, next, matched := flagValue(words, i, word, flag.names)
			if !matched {
				continue
			}
			if value == nil {
				return Request{}, false
			}
			flag.set(*value)
			i, read = next, true
			break
		}
		if read {
			continue
		}
		if valueFlags[word] {
			// A value the shell splits can hold more flags.
			if i+1 < len(words) && words[i+1].Splits {
				return Request{}, false
			}
			i++
		}
	}
	return r, true
}

// skipsDynamicValue reports a word that needs expansion but is only the attached
// value of a flag the gate does not read, as in --body="$(cat notes)". A value
// the shell splits can hold more flags, so it is not skipped.
func skipsDynamicValue(w shellsyntax.Word) bool {
	name, _, attached := strings.Cut(w.Raw, "=")
	return attached && !w.Splits && strings.HasPrefix(name, "--") && valueFlags[name]
}

// flagValue reads the flag word at words[i] as one of names: its value (nil when
// that value needs expansion) and the index of the last word it used.
func flagValue(words []shellsyntax.Word, i int, word string, names []string) (value *string, last int, matched bool) {
	for _, name := range names {
		switch {
		case word == name:
			if i+1 >= len(words) {
				empty := ""
				return &empty, i, true
			}
			v, ok := shellsyntax.FixedValue(words[i+1])
			if !ok {
				return nil, i + 1, true
			}
			return &v, i + 1, true
		case strings.HasPrefix(name, "--") && strings.HasPrefix(word, name+"="):
			v := word[len(name)+1:]
			return &v, i, true
		case !strings.HasPrefix(name, "--") && strings.HasPrefix(word, name) && len(word) > len(name):
			v := word[len(name):]
			return &v, i, true
		}
	}
	return nil, i, false
}

// MCPRequest reads a GitHub MCP server's create_pull_request call, which runs in cwd.
func MCPRequest(toolName string, input map[string]any, cwd string) (Request, bool) {
	if !strings.HasPrefix(toolName, "mcp__") || !strings.HasSuffix(toolName, "__create_pull_request") {
		return Request{}, false
	}
	field := func(key string) string {
		v, _ := input[key].(string)
		return v
	}
	return Request{Base: field("base"), Head: field("head"), HasHead: true, Dir: cwd, MCP: true,
		Owner: field("owner"), Name: field("repo")}, true
}

// forThisBranch reports whether the pull request is HEAD's: it runs in a known
// directory, names no other repository, and its head, when it names one, is the
// checked-out branch. An MCP call's owner and repository must be origin's, and a
// head's owner prefix the same owner.
func (r Request) forThisBranch() bool {
	if r.Dir == "" || r.Elsewhere || r.DryRun {
		return false
	}
	if r.MCP && !originNames(r.Dir, r.Owner, r.Name) {
		return false
	}
	if !r.HasHead {
		return true
	}
	owner, branch := "", r.Head
	if i := strings.LastIndex(r.Head, ":"); i >= 0 {
		owner, branch = r.Head[:i], r.Head[i+1:]
	}
	if owner != "" && r.MCP && !strings.EqualFold(owner, r.Owner) {
		return false
	}
	current, ok := git(r.Dir, "symbolic-ref", "--short", "-q", "HEAD")
	return branch != "" && ok && branch == current
}

// originNames reports whether origin's URL ends in owner/name, with or without .git.
func originNames(dir, owner, name string) bool {
	url, ok := git(dir, "remote", "get-url", "origin")
	if !ok || url == "" || owner == "" || name == "" {
		return false
	}
	path := strings.TrimRight(strings.ReplaceAll(strings.TrimSuffix(url, ".git"), ":", "/"), "/")
	parts := strings.Split(path, "/")
	return len(parts) >= 2 && strings.EqualFold(parts[len(parts)-2], owner) &&
		strings.EqualFold(parts[len(parts)-1], name)
}

// remoteBase is the ref a pull request's base names here: with none named, the
// branch's gh-merge-base setting, which gh pr create reads; then origin's branch of
// that name when this checkout tracks it, since gh names a branch on the remote.
func remoteBase(dir, base string) string {
	if base == "" {
		if branch, ok := git(dir, "symbolic-ref", "--short", "-q", "HEAD"); ok && branch != "" {
			base, _ = git(dir, "config", "--get", "branch."+branch+".gh-merge-base")
		}
	}
	if base != "" {
		if _, ok := git(dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+base); ok {
			return "origin/" + base
		}
	}
	return base
}

func git(dir string, args ...string) (string, bool) {
	out, ok := gate.Git(dir, gitTimeout, append([]string{"-C", dir}, args...)...)
	return strings.TrimSpace(out), ok
}

// BlockReason is the deny reason, naming the base and the repository the query read.
func BlockReason(c branchreview.Coverage) string {
	base := c.BaseRef
	if base == "" {
		base = c.Base
	}
	if base == "" {
		base = "its base"
	}
	count := strconv.Itoa(c.Commits) + " commits"
	if c.Commits == 1 {
		count = "1 commit"
	}
	where, flag := "", ""
	if c.Repo != "" {
		where, flag = " in repository "+c.Repo, " -C "+shellword.Quote(c.Repo)
	}
	return "Steer's before-PR review gate holds this pull request: the branch has " + count +
		" since " + base + " and HEAD" + where + " has no branch review. Run the steer-review skill" +
		where + " against base " + base + " (steer" + flag + " review branch --base " + base +
		"), which records the rulings, then run gh pr create again."
}
