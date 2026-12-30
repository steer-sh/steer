// Package testhome points a test's home directory at a path on every platform.
package testhome

import (
	"testing"

	"github.com/steer-sh/steer-cli/internal/harness"
)

// Vars names the environment variables that steer a test away from its home
// or toward a harness: STEER_HARNESS and every registered harness's HomeEnv,
// DetectEnv and HookEnv.
func Vars() []string {
	vars := []string{"STEER_HARNESS"}
	for _, h := range harness.All() {
		for _, v := range []string{h.HomeEnv, h.DetectEnv, h.HookEnv} {
			if v != "" {
				vars = append(vars, v)
			}
		}
	}
	return vars
}

// Set makes dir the directory os.UserHomeDir reports for the rest of the test:
// it reads HOME on Unix and USERPROFILE on Windows, so Set sets both. It also
// clears Vars, so every harness resolves its directory under dir and none reads
// as the session the test runs in.
func Set(t testing.TB, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	for _, v := range Vars() {
		t.Setenv(v, "")
	}
}
