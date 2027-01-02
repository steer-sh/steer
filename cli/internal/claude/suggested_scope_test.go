package claude

import (
	"strings"
	"testing"
)

// A command a refusal suggests acts on the store that refused. Without --scope it
// reads the project store, whichever store held the entry.
func TestARefusalSuggestsACommandForItsOwnStore(t *testing.T) {
	for _, scope := range []string{ProjectScope, GlobalScope} {
		t.Run(scope, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			withProjectTempDir(t)

			guard := func(name, file string) error {
				_, err := InstallManagedHook(scope, InstallManagedHookInput{
					HookName: name,
					FileName: file,
					Rule:     "the guard rule of " + name,
					Content:  []byte("#!/usr/bin/env python3\nimport sys\n\ndef main():\n    sys.exit(0)\n"),
					Metadata: HookInstallMetadata{Source: SourceGenerated},
				})
				return err
			}
			rule := func(id, text string) error {
				_, err := InstallManagedRule(scope, id, text)
				return err
			}
			addendum := func(id, text string) error {
				_, err := InstallAddendum(scope, id, text)
				return err
			}
			for _, err := range []error{
				rule("a-rule", "the rule text"),
				addendum("an-entry", "the entry text"),
				guard("a-guard", "shared.py"),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}

			for _, c := range []struct {
				err  error
				want string
			}{
				{guard("a-rule", ""), "`steer rules remove a-rule --scope " + scope + "`"},
				{guard("an-entry", ""), "`steer commit-gate addendum remove an-entry --scope " + scope + "`"},
				{guard("b-guard", "shared.py"), "`steer remove a-guard --scope " + scope + "`"},
				{rule("b-rule", "the rule text"), "`steer rules add a-rule --scope " + scope + " --rule"},
				{addendum("b-entry", "the entry text"), "`steer commit-gate addendum add an-entry --scope " + scope + " --text"},
			} {
				if c.err == nil || !strings.Contains(c.err.Error(), c.want) {
					t.Errorf("err = %v, want it to suggest %s", c.err, c.want)
				}
			}
		})
	}
}
