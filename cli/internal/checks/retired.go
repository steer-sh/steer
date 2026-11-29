package checks

import (
	"fmt"
	"strings"
)

// GoTestRebind is the command that binds a go-test declaration's test again as a
// script check.
const GoTestRebind = "steer check add <id> --script <path> --input <test file>"

// GoTestShimNotice is the line `steer check go-test` prints before it runs go test.
const GoTestShimNotice = "steer check go-test is retired: in check.sh, replace `steer check go-test -- <args>` with `go test <args>`"

// GoTestRetired says that the go-test binding runs nothing and names its
// replacement.
const GoTestRetired = "the go-test binding no longer runs: bind its test as a script check with `" +
	GoTestRebind + "`, which replaces the declaration (see `steer check guide`)"

// RetiredGoTests returns the ids of the go-test declarations in decls.
func RetiredGoTests(decls []Declaration) []string {
	var ids []string
	for _, d := range decls {
		if d.Kind == KindGoTest {
			ids = append(ids, d.ID)
		}
	}
	return ids
}

// RetiredReason is GoTestRetired for the check id.
func RetiredReason(id string) string {
	return strings.ReplaceAll(GoTestRetired, "<id>", id)
}

// RetiredError reports go-test declarations that keep a run from passing.
func RetiredError(ids []string) error {
	return fmt.Errorf("the check manifest declares go-test checks: %s; %s",
		strings.Join(ids, ", "), GoTestRetired)
}
