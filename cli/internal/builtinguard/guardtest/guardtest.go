// Package guardtest drives the global guard master from a test, as a harness
// would: one PreToolUse payload on stdin, one reply on stdout.
package guardtest

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"testing"

	"github.com/steer-sh/steer-cli/internal/claude"
)

// Fire sends one tool call from cwd to the global master and returns its reason
// when it denies, or "" when it allows.
func Fire(t testing.TB, cwd, toolName string, toolInput map[string]any) string {
	t.Helper()
	master, err := claude.GetMasterHookPath(claude.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": toolName,
		"tool_input": toolInput, "cwd": cwd, "session_id": "guardtest"})
	cmd := exec.Command("python3", master)
	cmd.Dir = cwd
	cmd.Stdin = bytes.NewReader(payload)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return ""
	}
	var reply struct {
		HookSpecificOutput struct {
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		t.Fatalf("master output %q: %v", out, err)
	}
	if reply.HookSpecificOutput.PermissionDecision != "deny" {
		return ""
	}
	return reply.HookSpecificOutput.PermissionDecisionReason
}
