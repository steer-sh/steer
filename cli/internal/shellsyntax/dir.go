package shellsyntax

import (
	"os"
	"path/filepath"
	"strings"
)

// DirMove is a call that moves the shell's working directory: a cd or pushd. Path
// is its static operand when Known; a popd, or a cd or pushd whose target the source
// does not name, is not Known.
type DirMove struct {
	Call  Call
	Path  Word
	Known bool
}

// DirMoves returns the cd, pushd and popd calls before p.Calls[index] whose shell is
// that call's or one enclosing it, so each one moves the directory it runs in. A
// call whose words hold the target, as in cd "$(target)", runs after it.
func (p *Program) DirMoves(index int) []DirMove {
	target := p.Calls[index]
	var out []DirMove
	for _, call := range p.Calls[:index] {
		if !ScopeAffects(call.Scopes, target.Scopes) || len(call.Args) == 0 ||
			call.Start <= target.Start && target.End <= call.End {
			continue
		}
		switch call.Args[0].Base() {
		case "cd":
			path, ok := cdOperand(call.Args[1:])
			out = append(out, DirMove{Call: call, Path: path, Known: ok})
		case "pushd":
			path, ok := pushdOperand(call.Args[1:])
			out = append(out, DirMove{Call: call, Path: path, Known: ok})
		case "popd":
			out = append(out, DirMove{Call: call})
		}
	}
	return out
}

// WorkDir returns the directory p.Calls[index] runs in when the shell starts in
// base, after its DirMoves; ok is false when one of them is not Known.
func (p *Program) WorkDir(index int, base string) (dir string, ok bool) {
	dir = base
	for _, move := range p.DirMoves(index) {
		if !move.Known {
			return "", false
		}
		dir = ResolveDir(move.Path.Value, move.Path.TildePrefix(), dir)
	}
	return dir, true
}

// ScopeAffects reports whether a call in the scopes candidate runs in the shell of
// a call in the scopes target, or in one enclosing it.
func ScopeAffects(candidate, target []int) bool {
	if len(candidate) > len(target) {
		return false
	}
	for i := range candidate {
		if candidate[i] != target[i] {
			return false
		}
	}
	return true
}

// cdOperand is the directory a cd names past its flags; ok is false for none
// (cd alone, cd -) or a word that needs expansion.
func cdOperand(args []Word) (Word, bool) {
	for _, arg := range args {
		if !arg.Static {
			return Word{}, false
		}
		if arg.Value == "--" || strings.HasPrefix(arg.Value, "-") {
			continue
		}
		return arg, true
	}
	return Word{}, false
}

// pushdOperand is the directory a pushd names. A flag (-n stays put) or a +N or
// -N stack rotation, an expansion, or no operand (a swap) leaves it unknown.
func pushdOperand(args []Word) (Word, bool) {
	if len(args) == 0 || !args[0].Static || strings.HasPrefix(args[0].Value, "-") ||
		strings.HasPrefix(args[0].Value, "+") {
		return Word{}, false
	}
	return args[0], true
}

// ExpandTilde returns token with a leading ~ or ~/ replaced by the home directory
// when tilde says the shell expands it.
func ExpandTilde(token string, tilde bool) string {
	if !tilde || !strings.HasPrefix(token, "~") {
		return token
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return token
	}
	if token == "~" {
		return home
	}
	if strings.HasPrefix(token, "~/") {
		return filepath.Join(home, token[2:])
	}
	return token
}

// ResolveDir returns the directory token names from base.
func ResolveDir(token string, tilde bool, base string) string {
	path := ExpandTilde(token, tilde)
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}
