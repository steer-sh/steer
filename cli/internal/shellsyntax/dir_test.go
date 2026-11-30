package shellsyntax

import (
	"slices"
	"testing"
)

// WorkDir follows the cd and pushd calls in the target call's shell or one
// enclosing it, and reads no directory where a move's target is unknown.
func TestWorkDirFollowsTheMovesInTheCallsShell(t *testing.T) {
	cases := []struct {
		source, want string
		ok           bool
	}{
		{"cd sub && target", "/base/sub", true},
		{"cd /abs; cd rel; target", "/abs/rel", true},
		{"pushd sub >/dev/null && target", "/base/sub", true},
		{"(cd other) && target", "/base", true},
		{"cd outer && (cd inner && target)", "/base/outer/inner", true},
		{`cd outer && x="$(target)"`, "/base/outer", true},
		{"target && cd later", "/base", true},
		{`cd sub && cd "$(target)"`, "/base/sub", true},
		{"cd - && target", "", false},
		{"cd && target", "", false},
		{`cd "$DIR" && target`, "", false},
		{"pushd sub; popd; target", "", false},
		{"pushd +1 && target", "", false},
		{"pushd -n sub && target", "", false},
		{"pushd && target", "", false},
	}
	for _, c := range cases {
		p, err := Parse(c.source)
		if err != nil {
			t.Fatalf("%s: %v", c.source, err)
		}
		index := slices.IndexFunc(p.Calls, func(call Call) bool { return call.Args[0].Value == "target" })
		if got, ok := p.WorkDir(index, "/base"); got != c.want || ok != c.ok {
			t.Errorf("%s: WorkDir = %q, %v; want %q, %v", c.source, got, ok, c.want, c.ok)
		}
	}
}
