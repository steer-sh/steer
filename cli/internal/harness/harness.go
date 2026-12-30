// Package harness names the coding agents Steer installs into and describes what
// each one exposes. Core packages depend on this registry, never on a concrete
// harness adapter.
package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/steer-sh/steer-cli/internal/steerpath"
)

type ID string

const (
	// Unknown is the result of detection with no marker present. It is a valid
	// value: a mutation reaching it must name its target explicitly.
	Unknown    ID = ""
	ClaudeCode ID = "claude-code"
	Codex      ID = "codex"
	Pi         ID = "pi"
	Copilot    ID = "copilot"
)

const (
	ProjectScope = "project"
	GlobalScope  = "global"
)

// Capabilities records what a harness offers Steer. A false field means the
// harness has no equivalent event or evidence source.
type Capabilities struct {
	// HookRegistration: Steer can write hook registrations for this harness.
	HookRegistration bool
	// Transcripts: the harness writes session transcripts Steer can mine.
	Transcripts bool
	// LedgerHarvest: a commit-gate ledger harvest (gate/harvests) reads this
	// harness's transcripts for the ledgers its review sequences owe.
	LedgerHarvest bool
	// SubagentThreads: transcripts carry subagent threads under a root session.
	SubagentThreads bool
	// TrustReview: a hook stays inert until the operator trusts its current
	// definition, so registration alone does not prove enforcement.
	TrustReview bool
}

// Harness is one registry entry.
type Harness struct {
	ID          ID
	DisplayName string
	// InstructionFile is the per-repository instruction document Steer appends
	// its managed rules section to.
	InstructionFile string
	// GlobalInstructionFile overrides InstructionFile for global scope. Empty
	// means the harness names one document at both scopes.
	GlobalInstructionFile string
	// ConfigDirName is the harness config directory, relative to a repository
	// root for project scope and to the user home for global scope.
	ConfigDirName string
	// GlobalDirName overrides ConfigDirName for global scope. Empty means the
	// harness names one directory at both scopes.
	GlobalDirName string
	// HomeEnv overrides the global config directory when set in the
	// environment. Empty means the harness reads no such variable.
	HomeEnv string
	// DetectEnv is the environment variable a live session of this harness
	// sets. Empty means Steer has no verified marker for it.
	DetectEnv string
	// HookEnv is the environment variable this harness sets in a hook process
	// it starts, where DetectEnv can be absent. Empty means the hook process
	// carries DetectEnv or no marker at all.
	HookEnv      string
	Capabilities Capabilities
}

var registry = map[ID]Harness{
	ClaudeCode: {
		ID:              ClaudeCode,
		DisplayName:     "Claude Code",
		InstructionFile: "CLAUDE.md",
		ConfigDirName:   ".claude",
		DetectEnv:       "CLAUDECODE",
		Capabilities: Capabilities{
			HookRegistration: true,
			Transcripts:      true,
			LedgerHarvest:    true,
			SubagentThreads:  true,
		},
	},
	Codex: {
		ID:              Codex,
		DisplayName:     "Codex",
		InstructionFile: "AGENTS.md",
		ConfigDirName:   ".codex",
		HomeEnv:         "CODEX_HOME",
		DetectEnv:       "CODEX_SESSION_ID",
		Capabilities: Capabilities{
			HookRegistration: true,
			Transcripts:      true,
			LedgerHarvest:    true,
			SubagentThreads:  true,
			TrustReview:      true,
		},
	},
	Pi: {
		ID:              Pi,
		DisplayName:     "Pi",
		InstructionFile: "AGENTS.md",
		ConfigDirName:   ".pi",
		GlobalDirName:   filepath.Join(".pi", "agent"),
		HomeEnv:         "PI_CODING_AGENT_DIR",
		DetectEnv:       "PI_CODING_AGENT",
		Capabilities: Capabilities{
			HookRegistration: true,
			Transcripts:      true,
			LedgerHarvest:    true,
			// Pi runs a project-local extension only once the operator trusts
			// it, so a registration will not prove enforcement here either.
			TrustReview: true,
		},
	},
	Copilot: {
		ID:          Copilot,
		DisplayName: "Copilot CLI",
		// Copilot CLI reads a repository's CLAUDE.md and runs its
		// .claude/settings.json hooks, so its project scope is Claude Code's: a
		// second project registration would run the master twice per call.
		InstructionFile:       "CLAUDE.md",
		GlobalInstructionFile: "copilot-instructions.md",
		ConfigDirName:         ".claude",
		GlobalDirName:         ".copilot",
		HomeEnv:               "COPILOT_HOME",
		DetectEnv:             "COPILOT_AGENT_SESSION_ID",
		HookEnv:               CopilotHookEnv,
		Capabilities: Capabilities{
			HookRegistration: true,
			Transcripts:      true,
			SubagentThreads:  true,
		},
	},
}

// Installed reports whether this harness's global configuration directory exists.
// A harness Steer can register into but that the operator never installed is not
// a target: writing there would create a config tree for an absent agent.
func (h Harness) Installed() bool {
	dir, err := h.ConfigDir(GlobalScope, "")
	if err != nil {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

// InstructionFileFor names the instruction document for scope.
func (h Harness) InstructionFileFor(scope string) string {
	if strings.EqualFold(strings.TrimSpace(scope), GlobalScope) && h.GlobalInstructionFile != "" {
		return h.GlobalInstructionFile
	}
	return h.InstructionFile
}

// Registrar is what an adapter offers the guard lifecycle: it registers the one
// master hook in its harness's own configuration, and it owns that harness's
// instruction document. The guard store itself is neutral and shared, so nothing
// here names a file inside it.
type Registrar interface {
	// Harness names the registry entry this adapter serves.
	Harness() Harness
	// RegisterMaster upserts the master guard hook, leaving unrelated hooks alone.
	RegisterMaster(scope string) error
	// RemoveMaster takes the master guard hook back out.
	RemoveMaster(scope string) error
	// SetRules replaces the managed rules section of the harness's instruction
	// document with exactly these rules. The lifecycle derives the set from the
	// manifest, so no caller has to remember the text of a rule it is replacing.
	SetRules(rules []string, scope string) error
	// InstructionPath names the document SetRules writes to, so a verifier can
	// read back what was written.
	InstructionPath(scope string) (string, error)
	// MasterRegistered reports whether this harness's configuration currently
	// invokes the master guard hook.
	MasterRegistered(scope string) (bool, error)
	// RegisteredMasterPath names the master file this harness's configuration
	// invokes, or "" when it invokes none. A migrated machine can hold a master
	// at both the legacy and the neutral path, so a reader asking about the
	// runtime in force has to ask the registration, never the store.
	RegisteredMasterPath(scope string) (string, error)
}

// Targets resolves a lifecycle target list. An empty list means the caller named
// no harness, and the answer is the fallback rather than nothing: a call that
// registered into Claude Code before Steer installed into a second harness must
// keep doing so.
func Targets(targets []Registrar, fallback Registrar) []Registrar {
	if len(targets) == 0 {
		return []Registrar{fallback}
	}
	return targets
}

// DisplayNames names the targets for a line a command prints after writing, so a
// Codex user reading "Claude Code" sees the mismatch.
func DisplayNames(targets []Registrar) string {
	names := make([]string, 0, len(targets))
	for _, target := range targets {
		names = append(names, target.Harness().DisplayName)
	}
	return strings.Join(names, ", ")
}

// order fixes the iteration order of All, so every listing renders the same way.
var order = []ID{ClaudeCode, Codex, Pi, Copilot}

// optional harnesses are ones most Steer users do not run. A reading names one only
// where its configuration directory exists or a registration or evidence for it
// does, and a command naming no harness writes to one only where its configuration
// directory exists.
var optional = map[ID]bool{Pi: true, Copilot: true}

// Optional reports whether a reading names the harness only where it is present.
func Optional(id ID) bool { return optional[id] }

// Unlisted reports whether a reading leaves the harness out unless a registration or
// evidence names it: an optional harness whose configuration directory is absent.
func Unlisted(id ID) bool { return optional[id] && !registry[id].Installed() }

// projectHost maps a harness whose project scope is another harness's project
// registration to that harness. Copilot CLI runs a repository's Claude Code hooks.
var projectHost = map[ID]ID{Copilot: ClaudeCode}

// BorrowsProject reports a harness whose project registration is another
// harness's, so a project-scope reading of it reads the other harness's files.
func BorrowsProject(id ID) bool {
	_, ok := projectHost[id]
	return ok
}

// ProjectRunners names the harnesses whose work a project registration of id
// records: id itself, then each harness that borrows that registration.
func ProjectRunners(id ID) []ID {
	out := []ID{id}
	for _, guest := range order {
		if projectHost[guest] == id {
			out = append(out, guest)
		}
	}
	return out
}

// CopilotHookEnv is set by Copilot CLI in every hook process it starts, including
// a repository's .claude/settings.json hooks, and not in the agent's shell commands.
// The guard runtime reads the same name (STEER_COPILOT_HOOK_ENV).
const CopilotHookEnv = "COPILOT_HOOK_DEPTH"

// Recorded names the harness a hook invoked as id records its work under. A hook
// registered for Claude Code that Copilot CLI runs records as Copilot.
func Recorded(id ID) ID {
	if id == ClaudeCode && os.Getenv(CopilotHookEnv) != "" {
		return Copilot
	}
	return id
}

// All returns every registered harness in a stable order.
func All() []Harness {
	out := make([]Harness, 0, len(order))
	for _, id := range order {
		out = append(out, registry[id])
	}
	return out
}

// Get returns the entry for id.
func Get(id ID) (Harness, bool) {
	h, ok := registry[id]
	return h, ok
}

// Parse normalizes an operator-supplied harness name. It accepts "claude" as an
// alias and reports an error for anything unregistered.
func Parse(name string) (ID, error) {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "claude" {
		trimmed = string(ClaudeCode)
	}
	if _, ok := registry[ID(trimmed)]; ok {
		return ID(trimmed), nil
	}
	all := names()
	return Unknown, fmt.Errorf("unknown harness %q: expected %s or %s", name,
		strings.Join(all[:len(all)-1], ", "), all[len(all)-1])
}

// ParseOrDetect resolves an explicit name, falling back to the invoking harness
// when name is empty.
func ParseOrDetect(name string) (ID, error) {
	if strings.TrimSpace(name) == "" {
		return Detect(), nil
	}
	return Parse(name)
}

func names() []string {
	out := make([]string, 0, len(order))
	for _, id := range order {
		out = append(out, string(id))
	}
	return out
}

// Detect names the harness running this process, from its session marker or, in
// a hook process, its hook marker. It returns Unknown from an ordinary shell, and from a nested session where more
// than one marker is set: a child harness inherits its parent's environment, so
// two markers name a process whose harness cannot be read off the environment
// at all. STEER_HARNESS resolves that case.
func Detect() ID {
	if id := strings.TrimSpace(os.Getenv("STEER_HARNESS")); id != "" {
		if parsed, err := Parse(id); err == nil {
			return parsed
		}
	}
	found := Unknown
	for _, id := range order {
		if !registry[id].marked() {
			continue
		}
		if found != Unknown {
			return Unknown
		}
		found = id
	}
	return found
}

// marked reports whether this process carries the harness's session or hook marker.
func (h Harness) marked() bool {
	for _, env := range []string{h.DetectEnv, h.HookEnv} {
		if env != "" && os.Getenv(env) != "" {
			return true
		}
	}
	return false
}

// ConfigDir resolves this harness's config directory for a scope. Under project
// scope it sits at the project root of cwd (steerpath.ProjectConfigDir).
func (h Harness) ConfigDir(scope, cwd string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case ProjectScope:
		root, err := steerpath.ProjectConfigDir(cwd)
		if err != nil {
			return "", err
		}
		return filepath.Join(root, h.ConfigDirName), nil
	case GlobalScope:
		if h.HomeEnv != "" {
			if configured := strings.TrimSpace(os.Getenv(h.HomeEnv)); configured != "" {
				return configured, nil
			}
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir := h.GlobalDirName
		if dir == "" {
			dir = h.ConfigDirName
		}
		return filepath.Join(home, dir), nil
	default:
		return "", fmt.Errorf("invalid scope %q: expected %q or %q", scope, ProjectScope, GlobalScope)
	}
}
