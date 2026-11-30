// Package builtinguard owns the lifecycle of a guard Steer ships in its binary and
// installs in the global store according to a setting: reading the store against
// the copy this binary carries, and installing, updating or removing it.
package builtinguard

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/steer-sh/steer-cli/internal/builtinguard/policy"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/hookstore"
)

//go:embed shell.py
var shellHelpers []byte

// ShellMarker is the line in a guard's source where WithShellHelpers places the
// shared shell-word helpers.
const ShellMarker = "# steer: shell helpers\n"

// WithShellHelpers returns a guard's source with the shared shell-word helpers in
// place of its ShellMarker line. A source without the marker is a build defect, so
// it panics.
func WithShellHelpers(source []byte) []byte {
	if !bytes.Contains(source, []byte(ShellMarker)) {
		panic("builtinguard: guard source carries no " + strings.TrimSpace(ShellMarker) + " line")
	}
	return bytes.Replace(source, []byte(ShellMarker), shellHelpers, 1)
}

// Guard is one built-in guard: what this binary installs under HookName, and the
// policy every reader looks up by that id. Its file is HookName + ".py".
type Guard struct {
	policy.Policy
	// Rule is the line the guard adds to each harness's Steer Rules section.
	Rule string
	// HookVersion labels the guard's revision in the manifest.
	HookVersion string
	// Content is the guard's source.
	Content []byte
	// OffReason is the removal reason an archive or log records when the setting
	// turns the guard off.
	OffReason string
	// Legacy, when set, reports whether a manifest entry under HookName is an
	// earlier Steer's copy of this guard, which reads outdated and is replaced.
	Legacy func(claude.ManifestEntry) bool
}

// Installed states of a store's built-in guard.
const (
	// StoreAbsent: the store holds no guard of that id.
	StoreAbsent = "absent"
	// StoreCurrent: the store holds the guard this binary installs.
	StoreCurrent = "current"
	// StoreOutdated: the store holds Steer's guard under that id with other bytes
	// or metadata, or an earlier Steer's copy that Legacy recognizes.
	StoreOutdated = "outdated"
	// StoreForeign: the id belongs to a guard Steer did not install, or the store
	// holds a file of the guard's name that no manifest entry owns and whose bytes
	// are not this binary's guard.
	StoreForeign = "foreign"
)

// Change is what Reconcile did to the global store.
type Change string

const (
	Unchanged Change = ""
	Installed Change = "installed"
	Updated   Change = "updated"
	Removed   Change = "removed"
)

// Options controls one Reconcile.
type Options struct {
	// Unverified skips the fixture rerun that follows consolidation.
	Unverified bool
}

// FileName is the guard's file in the store.
func (g Guard) FileName() string { return g.HookName + ".py" }

// Desired is the guard this binary installs.
func (g Guard) Desired() claude.DesiredHook {
	return claude.DesiredHook{
		HookName: g.HookName,
		FileName: g.FileName(),
		Rule:     g.Rule,
		Content:  g.Content,
		Metadata: claude.HookInstallMetadata{
			Source:        claude.SourceSteer,
			SourceID:      g.HookName,
			PromptVersion: "none",
			HookVersion:   g.HookVersion,
		},
	}
}

func (g Guard) legacy(entry claude.ManifestEntry) bool {
	return g.Legacy != nil && g.Legacy(entry)
}

// LegacyIn reports whether the scope's store holds an earlier Steer's copy.
func (g Guard) LegacyIn(scope string) (bool, error) {
	manifest, err := claude.LoadManifest(scope)
	if err != nil {
		return false, err
	}
	entry, ok := manifest.Hooks[g.HookName]
	return ok && g.legacy(entry), nil
}

// StoreState reads the scope's guard against Desired.
func (g Guard) StoreState(scope string) (string, error) {
	manifest, err := claude.LoadManifest(scope)
	if err != nil {
		return "", err
	}
	entry, ok := manifest.Hooks[g.HookName]
	if !ok {
		return g.unownedFileState(scope, manifest)
	}
	if g.legacy(entry) {
		return StoreOutdated, nil
	}
	if strings.ToLower(strings.TrimSpace(entry.Source)) != claude.SourceSteer {
		return StoreForeign, nil
	}
	desired := g.Desired()
	if strings.TrimSpace(entry.HookVersion) != g.HookVersion || strings.TrimSpace(entry.RuleHash) != claude.HashRule(g.Rule) {
		return StoreOutdated, nil
	}
	if file := strings.TrimSpace(entry.File); file != "" && file != desired.FileName {
		return StoreOutdated, nil
	}
	dir, err := claude.GetHooksDir(scope)
	if err != nil {
		return "", err
	}
	actual, err := os.ReadFile(filepath.Join(dir, desired.FileName))
	if os.IsNotExist(err) {
		return StoreOutdated, nil
	}
	if err != nil {
		return "", err
	}
	want, err := claude.DesiredFileContent(desired)
	if err != nil {
		return "", err
	}
	if claude.ContentSHA256(actual) != claude.ContentSHA256(want) {
		return StoreOutdated, nil
	}
	return StoreCurrent, nil
}

// unownedFileState reads a store with no entry for the guard: absent, unless
// another entry owns a file of the guard's name, or such a file holds other bytes
// in the store read now or the neutral store an install writes after migrating,
// which an install would overwrite unarchived.
func (g Guard) unownedFileState(scope string, manifest *claude.Manifest) (string, error) {
	if g.fileOwner(manifest) != "" {
		return StoreForeign, nil
	}
	paths, err := g.guardPaths(scope)
	if err != nil {
		return "", err
	}
	want, err := claude.DesiredFileContent(g.Desired())
	if err != nil {
		return "", err
	}
	for _, path := range paths {
		actual, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if claude.ContentSHA256(actual) != claude.ContentSHA256(want) {
			return StoreForeign, nil
		}
	}
	return StoreAbsent, nil
}

// guardPaths are the places a file of the guard's name can sit in scope.
func (g Guard) guardPaths(scope string) ([]string, error) {
	read, err := claude.GetHooksDir(scope)
	if err != nil {
		return nil, err
	}
	neutral, err := hookstore.Dir(scope)
	if err != nil {
		return nil, err
	}
	paths := []string{filepath.Join(read, g.FileName())}
	if neutral != read {
		paths = append(paths, filepath.Join(neutral, g.FileName()))
	}
	return paths, nil
}

// fileOwner names the entry other than the guard's own that owns a file of the
// guard's name, or "".
func (g Guard) fileOwner(manifest *claude.Manifest) string {
	for name, entry := range manifest.Hooks {
		if name != g.HookName && strings.TrimSpace(entry.File) == g.FileName() {
			return name
		}
	}
	return ""
}

// foreignError says what holds the guard's id or file, and how the user frees it.
func (g Guard) foreignError(scope string) error {
	manifest, err := claude.LoadManifest(scope)
	if err != nil {
		return err
	}
	if entry, ok := manifest.Hooks[g.HookName]; ok {
		return fmt.Errorf("the global guard %s (source %s) was not installed by Steer, so %s cannot be installed under its id; remove it with: steer remove %s --scope global",
			g.HookName, entry.Source, g.Label, g.HookName)
	}
	if owner := g.fileOwner(manifest); owner != "" {
		return fmt.Errorf("the global guard %s uses the file %s, so %s cannot be installed; remove it with: steer remove %s --scope global",
			owner, g.FileName(), g.Label, owner)
	}
	paths, err := g.guardPaths(scope)
	if err != nil {
		return err
	}
	return fmt.Errorf("a file no guard owns sits at %s, so %s cannot be installed; move it aside",
		strings.Join(paths, " or "), g.Label)
}

// Reconcile brings the global store in line with enabled: on, it installs or
// updates the guard and registers the master in targets; off, it removes it. It
// writes nothing while targets is empty, because those are the harnesses Steer is
// set up in and a guard registered nowhere protects nothing. A guard Steer did not
// install under the id is never replaced.
func (g Guard) Reconcile(enabled bool, targets []harness.Registrar, opts Options) (Change, error) {
	if len(targets) == 0 {
		return Unchanged, nil
	}
	scope := claude.GlobalScope
	state, err := g.StoreState(scope)
	if err != nil {
		return Unchanged, err
	}
	if !enabled {
		if state == StoreAbsent || state == StoreForeign {
			return Unchanged, nil
		}
		legacy, err := g.LegacyIn(scope)
		if err != nil {
			return Unchanged, err
		}
		removeOpts := claude.RemoveOptions{ShippedCopy: !legacy, Unverified: opts.Unverified,
			Reason: g.OffReason}
		if _, err := claude.RemoveManagedHook(scope, g.HookName, removeOpts, targets...); err != nil {
			return Unchanged, err
		}
		return Removed, nil
	}
	switch state {
	case StoreForeign:
		return Unchanged, g.foreignError(scope)
	case StoreCurrent:
		drifted, _, err := claude.TargetDrift(scope, g.Rule, targets)
		if err != nil {
			return Unchanged, err
		}
		// A master that does not carry the guard runs none of it; the install
		// consolidates it again.
		if !drifted && claude.MasterCovers(scope) == nil {
			return Unchanged, nil
		}
	}
	desired := g.Desired()
	if _, err := claude.InstallManagedHook(scope, claude.InstallManagedHookInput{
		HookName:   desired.HookName,
		FileName:   desired.FileName,
		Rule:       desired.Rule,
		Content:    desired.Content,
		Metadata:   desired.Metadata,
		Unverified: opts.Unverified,
	}, targets...); err != nil {
		return Unchanged, err
	}
	if state == StoreAbsent {
		return Installed, nil
	}
	return Updated, nil
}
