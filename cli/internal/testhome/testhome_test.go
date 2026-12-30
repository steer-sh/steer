package testhome

import (
	"os"
	"testing"

	"github.com/steer-sh/steer-cli/internal/harness"
)

// TestSetClearsEveryHarnessVariable runs Set under a shell where every
// registered harness's home override and session marker is set, as inside a
// live session, and requires each to read empty afterwards.
func TestSetClearsEveryHarnessVariable(t *testing.T) {
	var vars []string
	for _, h := range harness.All() {
		vars = append(vars, h.HomeEnv, h.DetectEnv, h.HookEnv)
	}
	for _, v := range vars {
		if v != "" {
			t.Setenv(v, "/operator")
		}
	}
	Set(t, t.TempDir())
	for _, v := range vars {
		if v != "" && os.Getenv(v) != "" {
			t.Errorf("%s = %q after Set; want empty", v, os.Getenv(v))
		}
	}
}
