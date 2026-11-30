package shellsyntax

import (
	"slices"
	"testing"
)

// Sets finds a variable a call's own prefix assigns, or an export before it in its
// shell or one enclosing it, and no other assignment.
func TestSetsReadsPrefixesAndExportsInTheCallsShell(t *testing.T) {
	cases := []struct {
		source string
		want   bool
	}{
		{"X=1 target", true},
		{"export X=1; target", true},
		{"export X && target", true},
		{"export X=1 && (target)", true},
		{"X=1 other; target", false},
		{"X=1; target", false},
		{"(export X=1); target", false},
		{"target; export X=1", false},
		{"export Y=1; target", false},
		{"x=$(X=1 other) target", false},
	}
	for _, c := range cases {
		p, err := Parse(c.source)
		if err != nil {
			t.Fatalf("%s: %v", c.source, err)
		}
		index := slices.IndexFunc(p.Calls, func(call Call) bool { return call.Args[0].Value == "target" })
		if got := p.Sets(index, "X"); got != c.want {
			t.Errorf("%s: Sets(X) = %v, want %v", c.source, got, c.want)
		}
	}
}
