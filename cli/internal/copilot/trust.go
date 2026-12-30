package copilot

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/steerpath"
)

// configFileName is Copilot CLI's machine state under its home, which holds the
// persisted trustedFolders list.
const configFileName = "config.json"

// ProjectChannelRuns reports whether Copilot CLI runs, at the working directory,
// Claude Code's project registration of a channel (claude.ProjectChannelRuns).
// Copilot runs a repository's hooks only in a folder it trusts, and a hook can
// read only the trust Copilot persisted, so trust granted for one session reads
// as untrusted and the global hook still acts.
func ProjectChannelRuns(event, matcher, args string, minTimeout int) bool {
	root, err := steerpath.ProjectRootOf("")
	if err != nil || !TrustsFolder(root) {
		return false
	}
	return claude.ProjectChannelRuns(event, matcher, args, minTimeout)
}

// TrustsFolder reports whether Copilot CLI's persisted trustedFolders list names
// dir itself. A folder that only lies inside a listed one, or a list that cannot
// be read, is not trusted.
func TrustsFolder(dir string) bool {
	home, err := globalDir()
	if err != nil {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(home, configFileName))
	if err != nil {
		return false
	}
	var config struct {
		TrustedFolders []string `json:"trustedFolders"`
	}
	if json.Unmarshal(stripComments(raw), &config) != nil {
		return false
	}
	want, err := steerpath.PhysicalDir(dir)
	if err != nil {
		return false
	}
	for _, folder := range config.TrustedFolders {
		if folder == "" {
			continue
		}
		if got, err := steerpath.PhysicalDir(folder); err == nil && got == want {
			return true
		}
	}
	return false
}

// stripComments blanks the // and /* */ comments outside strings in a JSON
// document Copilot CLI writes with comment lines.
func stripComments(raw []byte) []byte {
	out := make([]byte, 0, len(raw))
	inString, escaped := false, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case inString:
			out = append(out, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(raw) && raw[i+1] == '/':
			for i < len(raw) && raw[i] != '\n' {
				i++
			}
			out = append(out, '\n')
		case c == '/' && i+1 < len(raw) && raw[i+1] == '*':
			i += 2
			for i+1 < len(raw) && !(raw[i] == '*' && raw[i+1] == '/') {
				i++
			}
			i++
			out = append(out, ' ')
		default:
			out = append(out, c)
		}
	}
	return out
}
