package claude

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/harness"
)

// markerHookContent blocks on a marker in whichever field the virtual edit
// carries. It handles Edit, Write and Bash only, which is what a generated guard
// is written against — never MultiEdit or apply_patch.
const markerHookContent = `#!/usr/bin/env python3
import sys
import json

def main():
    data = json.load(sys.stdin)
    if data.get("tool_name") not in ("Edit", "Write", "Bash"):
        sys.exit(0)
    tool_input = data.get("tool_input", {})
    for key in ("command", "content", "new_string"):
        value = tool_input.get(key, "")
        if "FORBIDDEN" in value:
            print(json.dumps({
                "decision": "block",
                "continue": True,
                "stopReason": "forbidden in " + tool_input.get("file_path", "<no file>"),
                "systemMessage": "marker hook blocked a change",
            }))
            sys.exit(0)
    sys.exit(0)

if __name__ == "__main__":
    main()
`

// bashOnlyHookContent blocks on any Bash call at all. It proves apply_patch is
// never presented as a shell command: Codex carries a patch in the same
// tool_input.command a shell call uses.
const bashOnlyHookContent = `#!/usr/bin/env python3
import sys
import json

def main():
    data = json.load(sys.stdin)
    if data.get("tool_name") == "Bash":
        print(json.dumps({"decision": "block", "stopReason": "no shell"}))
    sys.exit(0)

if __name__ == "__main__":
    main()
`

// removalHookContent blocks on a marker in the text an edit removes.
const removalHookContent = `#!/usr/bin/env python3
import sys
import json

def main():
    data = json.load(sys.stdin)
    tool_input = data.get("tool_input", {})
    if "FORBIDDEN" in tool_input.get("old_string", ""):
        print(json.dumps({
            "decision": "block",
            "stopReason": "removes FORBIDDEN from " + tool_input.get("file_path", "<no file>"),
        }))
    sys.exit(0)

if __name__ == "__main__":
    main()
`

// deleteHookContent blocks on a whole-file deletion.
const deleteHookContent = `#!/usr/bin/env python3
import sys
import json

def main():
    data = json.load(sys.stdin)
    tool_input = data.get("tool_input", {})
    if tool_input.get("steer_operation") == "delete":
        print(json.dumps({
            "decision": "block",
            "stopReason": "deletes " + tool_input.get("file_path", "<no file>"),
        }))
    sys.exit(0)

if __name__ == "__main__":
    main()
`

// echoHookContent blocks on every Edit and returns its tool_input as the reason.
const echoHookContent = `#!/usr/bin/env python3
import sys
import json

def main():
    data = json.load(sys.stdin)
    if data.get("tool_name") == "Edit":
        print(json.dumps({
            "decision": "block",
            "stopReason": json.dumps(data.get("tool_input"), sort_keys=True),
        }))
    sys.exit(0)

if __name__ == "__main__":
    main()
`

func installGuard(t *testing.T, name, content string) {
	t.Helper()
	_, err := InstallManagedHook(ProjectScope, InstallManagedHookInput{
		HookName: name,
		FileName: name + ".py",
		Rule:     "no FORBIDDEN",
		Content:  []byte(content),
		Metadata: HookInstallMetadata{Source: SourceGenerated},
	})
	if err != nil {
		t.Fatalf("InstallManagedHook(%s) error: %v", name, err)
	}
}

func runMasterWithArgs(t *testing.T, payload string, args ...string) string {
	t.Helper()
	masterPath, err := GetMasterHookPath(ProjectScope)
	if err != nil {
		t.Fatalf("GetMasterHookPath error: %v", err)
	}
	cmd := exec.Command("python3", append([]string{masterPath}, args...)...)
	cmd.Stdin = strings.NewReader(payload)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("master hook failed: %v\noutput: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func readAudit(t *testing.T) []map[string]any {
	t.Helper()
	hooksDir, err := GetHooksDir(ProjectScope)
	if err != nil {
		t.Fatalf("GetHooksDir error: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(hooksDir, AuditLogName))
	if err != nil {
		t.Fatalf("audit log not written: %v", err)
	}
	rows := make([]map[string]any, 0, 1)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("audit line is not JSON: %v\nline: %s", err, line)
		}
		rows = append(rows, row)
	}
	return rows
}

// Every harness's tool shapes reach a guard written against
// Claude's Edit / Write / Bash contract.
func TestRuntimeNormalizesEveryToolShape(t *testing.T) {
	withProjectTempDir(t)
	requirePython3(t)
	installGuard(t, "marker-hook", markerHookContent)

	cases := []struct {
		name     string
		payload  string
		want     bool
		wantFile string
		why      string
	}{
		{"claude-bash", `{"tool_name":"Bash","tool_input":{"command":"echo FORBIDDEN"}}`,
			true, "", "a shell call passes through untouched"},
		{"claude-write", `{"tool_name":"Write","tool_input":{"file_path":"a.py","content":"FORBIDDEN"}}`,
			true, "a.py", "Write carries its body in content"},
		{"claude-edit", `{"tool_name":"Edit","tool_input":{"file_path":"a.py","new_string":"FORBIDDEN"}}`,
			true, "a.py", "Edit carries its body in new_string"},
		{"claude-multiedit", `{"tool_name":"MultiEdit","tool_input":{"file_path":"a.py","edits":[` +
			`{"new_string":"fine"},{"new_string":"FORBIDDEN"}]}}`,
			true, "a.py", "a guard that never handled MultiEdit sees every hunk of one"},
		{"claude-multiedit-clean", `{"tool_name":"MultiEdit","tool_input":{"file_path":"a.py","edits":[` +
			`{"new_string":"fine"},{"new_string":"also fine"}]}}`,
			false, "", "splitting a MultiEdit must not invent a block"},
		{"codex-bash", `{"tool_name":"Bash","tool_input":{"command":"echo FORBIDDEN"}}`,
			true, "", "Codex spells every shell path Bash too"},
		{"codex-apply-patch", `{"tool_name":"apply_patch","tool_input":{"command":` +
			`"*** Begin Patch\n*** Update File: one.py\n@@\n-old\n+clean\n*** Update File: two.py\n@@\n-old\n+FORBIDDEN\n*** End Patch"}}`,
			true, "two.py", "a multi-file patch is checked file by file"},
		{"codex-apply-patch-add", `{"tool_name":"apply_patch","tool_input":{"command":` +
			`"*** Begin Patch\n*** Add File: new.py\n+FORBIDDEN\n*** End Patch"}}`,
			true, "new.py", "an added file is a Write"},
		{"codex-apply-patch-removed-only", `{"tool_name":"apply_patch","tool_input":{"command":` +
			`"*** Begin Patch\n*** Update File: one.py\n@@\n-FORBIDDEN\n+clean\n context FORBIDDEN\n*** End Patch"}}`,
			false, "", "removed and context lines are what the file already survived"},
		{"codex-apply-patch-move", `{"tool_name":"apply_patch","tool_input":{"command":` +
			`"*** Begin Patch\n*** Update File: old.py\n*** Move to: new.py\n@@\n+FORBIDDEN\n*** End Patch"}}`,
			true, "new.py", "the rename target is the path that lands"},
		{"copilot-edit-patch", `{"tool_name":"Edit","tool_input":` +
			`"*** Begin Patch\n*** Update File: one.py\n@@\n-old\n+FORBIDDEN\n*** End Patch\n"}`,
			true, "one.py", "Copilot sends apply_patch as Edit with the patch as the whole input"},
		{"copilot-edit-patch-add", `{"tool_name":"Edit","tool_input":` +
			`"*** Begin Patch\n*** Add File: new.py\n+FORBIDDEN\n*** End Patch\n"}`,
			true, "new.py", "a file Copilot adds is a Write"},
		{"copilot-edit-fields", `{"tool_name":"Edit","tool_input":{"path":"one.py","old_str":"a","new_str":"FORBIDDEN"}}`,
			true, "one.py", "Copilot's edit tool names its fields path and new_str"},
		{"copilot-create-fields", `{"tool_name":"Write","tool_input":{"path":"new.py","file_text":"FORBIDDEN"}}`,
			true, "new.py", "Copilot's create tool names its fields path and file_text"},
		{"string-apply-patch", `{"tool_name":"apply_patch","tool_input":` +
			`"*** Begin Patch\n*** Update File: one.py\n@@\n+FORBIDDEN\n*** End Patch\n"}`,
			true, "one.py", "a patch string is a patch whatever the tool is named"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hooksDir, _ := GetHooksDir(ProjectScope)
			auditPath := filepath.Join(hooksDir, AuditLogName)
			_ = os.Remove(auditPath)

			out := runMasterWithArgs(t, tc.payload)
			blocked := masterBlocked(out)
			if blocked != tc.want {
				t.Fatalf("blocked = %v, want %v — %s\noutput: %s", blocked, tc.want, tc.why, out)
			}
			if !tc.want {
				return
			}
			rows := readAudit(t)
			if len(rows) != 1 {
				t.Fatalf("expected 1 audit row, got %d", len(rows))
			}
			if got := rows[0]["file_path"]; got != tc.wantFile {
				t.Fatalf("audit file_path = %v, want %q — %s", got, tc.wantFile, tc.why)
			}
		})
	}
}

// Every edit shape hands a guard the text it removes, and a whole-file deletion
// is marked rather than read from disk.
func TestRuntimeCarriesRemovedText(t *testing.T) {
	requirePython3(t)

	type guard struct{ name, content string }
	removal := []guard{{"removal-hook", removalHookContent}}
	cases := []struct {
		name        string
		guards      []guard
		payload     string
		want        bool
		wantFile    string
		wantSnippet string
		why         string
	}{
		{"native-edit", removal, `{"tool_name":"Edit","tool_input":{"file_path":"a.py",` +
			`"old_string":"FORBIDDEN","new_string":"clean"}}`,
			true, "a.py", "", "a native Edit already carries old_string"},
		{"multiedit", removal, `{"tool_name":"MultiEdit","tool_input":{"file_path":"a.py","edits":[` +
			`{"old_string":"fine","new_string":"fine"},{"old_string":"FORBIDDEN","new_string":""}]}}`,
			true, "a.py", "FORBIDDEN", "each MultiEdit hunk keeps its old_string"},
		{"patch-update-removed", removal, `{"tool_name":"apply_patch","tool_input":{"command":` +
			`"*** Begin Patch\n*** Update File: one.py\n@@\n-FORBIDDEN\n+clean\n*** End Patch"}}`,
			true, "one.py", "", "a patch's - lines are its removed text"},
		{"patch-update-context", removal, `{"tool_name":"apply_patch","tool_input":{"command":` +
			`"*** Begin Patch\n*** Update File: one.py\n@@\n context FORBIDDEN\n+clean\n*** End Patch"}}`,
			false, "", "", "context lines are not removed text"},
		{"patch-delete-removal-guard", removal, `{"tool_name":"apply_patch","tool_input":{"command":` +
			`"*** Begin Patch\n*** Delete File: gone.py\n*** End Patch"}}`,
			false, "", "", "a deletion carries no old_string for a removal guard to match"},
		{"patch-delete-delete-guard", []guard{{"delete-hook", deleteHookContent}},
			`{"tool_name":"apply_patch","tool_input":{"command":` +
				`"*** Begin Patch\n*** Delete File: gone.py\n*** End Patch"}}`,
			true, "gone.py", "", "a deletion is marked with steer_operation"},
		{"patch-move-delete-guard", []guard{{"delete-hook", deleteHookContent}},
			`{"tool_name":"apply_patch","tool_input":{"command":` +
				`"*** Begin Patch\n*** Update File: old.py\n*** Move to: new.py\n*** End Patch"}}`,
			true, "old.py", "", "a move takes the file off its old path as a deletion does"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withProjectTempDir(t)
			for _, g := range tc.guards {
				installGuard(t, g.name, g.content)
			}

			out := runMasterWithArgs(t, tc.payload)
			blocked := masterBlocked(out)
			if blocked != tc.want {
				t.Fatalf("blocked = %v, want %v — %s\noutput: %s", blocked, tc.want, tc.why, out)
			}
			if !tc.want {
				return
			}
			rows := readAudit(t)
			if len(rows) != 1 {
				t.Fatalf("expected 1 audit row, got %d", len(rows))
			}
			if got := rows[0]["file_path"]; got != tc.wantFile {
				t.Fatalf("audit file_path = %v, want %q — %s", got, tc.wantFile, tc.why)
			}
			if snippet, _ := rows[0]["snippet"].(string); !strings.Contains(snippet, tc.wantSnippet) {
				t.Fatalf("audit snippet = %q, want it to hold %q", snippet, tc.wantSnippet)
			}
		})
	}
}

// claudeDeny is the PreToolUse deny a master prints for Claude Code.
type claudeDeny struct {
	Decision           any    `json:"decision"`
	StopReason         any    `json:"stopReason"`
	SystemMessage      string `json:"systemMessage"`
	HookSpecificOutput *struct {
		HookEventName            string `json:"hookEventName"`
		PermissionDecision       string `json:"permissionDecision"`
		PermissionDecisionReason string `json:"permissionDecisionReason"`
	} `json:"hookSpecificOutput"`
}

// masterBlocked reports whether out is a master's Claude Code deny.
func masterBlocked(out string) bool {
	var reply claudeDeny
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		return false
	}
	return reply.HookSpecificOutput != nil && reply.HookSpecificOutput.PermissionDecision == "deny"
}

// masterReason returns the reason of a master's Claude Code deny, failing the
// test when out is not one.
func masterReason(t *testing.T, out string) string {
	t.Helper()
	if !masterBlocked(out) {
		t.Fatalf("not a Claude Code deny: %s", out)
	}
	var reply claudeDeny
	_ = json.Unmarshal([]byte(out), &reply)
	return reply.HookSpecificOutput.PermissionDecisionReason
}

// echoedInput decodes the tool_input that echoHookContent returned as its reason.
func echoedInput(t *testing.T, out string) map[string]any {
	t.Helper()
	reason := masterReason(t, out)
	reason, _, _ = strings.Cut(reason, "\n\n— steer hook:")
	var input map[string]any
	if err := json.Unmarshal([]byte(reason), &input); err != nil {
		t.Fatalf("echoed tool_input is not JSON: %v\n%s", err, reason)
	}
	return input
}

// A virtual edit carries exactly the fields the call sent: MultiEdit flags as
// sent or absent, and patch removals in order.
func TestRuntimeVirtualEditFieldsAsSent(t *testing.T) {
	withProjectTempDir(t)
	requirePython3(t)
	installGuard(t, "echo-hook", echoHookContent)

	multiEdit := func(entry string) string {
		return `{"tool_name":"MultiEdit","tool_input":{"file_path":"a.py","edits":[` + entry + `]}}`
	}
	patch := func(body string) string {
		return `{"tool_name":"apply_patch","tool_input":{"command":"*** Begin Patch\n` + body + `\n*** End Patch"}}`
	}
	cases := []struct {
		name    string
		payload string
		want    map[string]any
	}{
		{"multiedit-replace-all-true",
			multiEdit(`{"old_string":"x","new_string":"y","replace_all":true}`),
			map[string]any{"file_path": "a.py", "old_string": "x", "new_string": "y", "replace_all": true}},
		{"multiedit-replace-all-false",
			multiEdit(`{"old_string":"x","new_string":"y","replace_all":false}`),
			map[string]any{"file_path": "a.py", "old_string": "x", "new_string": "y", "replace_all": false}},
		{"multiedit-replace-all-absent",
			multiEdit(`{"old_string":"x","new_string":"y"}`),
			map[string]any{"file_path": "a.py", "old_string": "x", "new_string": "y"}},
		{"patch-two-hunks",
			patch(`*** Update File: one.py\n@@\n-a\n+c\n keep\n@@\n-b\n+d`),
			map[string]any{"file_path": "one.py", "old_string": "a\nb", "new_string": "c\nd"}},
		{"patch-adds-only",
			patch(`*** Update File: one.py\n@@\n+c`),
			map[string]any{"file_path": "one.py", "old_string": "", "new_string": "c"}},
		{"patch-delete",
			patch(`*** Delete File: gone.py`),
			map[string]any{"file_path": "gone.py", "steer_operation": "delete", "new_string": ""}},
		{"patch-move-source",
			patch(`*** Update File: old.py\n*** Move to: new.py\n@@\n-a\n+b`),
			map[string]any{"file_path": "old.py", "steer_operation": "delete", "new_string": "", "steer_move_to": "new.py"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := echoedInput(t, runMasterWithArgs(t, tc.payload))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("tool_input = %v, want %v", got, tc.want)
			}
		})
	}
}

// A patch reaches a guard as edits, never as the shell command its transport
// field would otherwise make it look like.
func TestRuntimeNeverPresentsAPatchAsAShellCommand(t *testing.T) {
	withProjectTempDir(t)
	requirePython3(t)
	installGuard(t, "bash-only-hook", bashOnlyHookContent)

	out := runMasterWithArgs(t, `{"tool_name":"apply_patch","tool_input":{"command":`+
		`"*** Begin Patch\n*** Update File: one.py\n@@\n+x = 1\n*** End Patch"}}`)
	if out != "" {
		t.Fatalf("a Bash-only guard fired on a patch: %s", out)
	}
}

// The block reply is rendered in the harness's own deny contract.
func TestRuntimeRendersTheNativeDeny(t *testing.T) {
	withProjectTempDir(t)
	requirePython3(t)
	installGuard(t, "marker-hook", markerHookContent)

	payload := `{"tool_name":"Bash","tool_input":{"command":"echo FORBIDDEN"}}`

	// Claude Code shows the model permissionDecisionReason on a deny; a
	// top-level stopReason reaches only the user.
	claude := runMasterWithArgs(t, payload)
	var claudeReply claudeDeny
	if err := json.Unmarshal([]byte(claude), &claudeReply); err != nil {
		t.Fatalf("Claude reply is not JSON: %v\n%s", err, claude)
	}
	if claudeReply.HookSpecificOutput == nil ||
		claudeReply.HookSpecificOutput.PermissionDecision != "deny" ||
		claudeReply.HookSpecificOutput.HookEventName != "PreToolUse" {
		t.Fatalf("Claude deny malformed: %s", claude)
	}
	if claudeReply.Decision != nil || claudeReply.StopReason != nil {
		t.Fatalf("Claude reply still carries the guard's own block fields: %s", claude)
	}
	if !strings.Contains(claudeReply.HookSpecificOutput.PermissionDecisionReason, "forbidden in") ||
		!strings.Contains(claudeReply.HookSpecificOutput.PermissionDecisionReason, "steer hook: marker-hook") {
		t.Fatalf("Claude reason lost the guard's reason or the footer: %s", claude)
	}
	if claudeReply.SystemMessage != "marker hook blocked a change" {
		t.Fatalf("Claude deny lost its systemMessage: %s", claude)
	}

	codex := runMasterWithArgs(t, payload, "--harness", "codex")
	var codexReply struct {
		Decision           any `json:"decision"`
		HookSpecificOutput *struct {
			HookEventName            string `json:"hookEventName"`
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(codex), &codexReply); err != nil {
		t.Fatalf("Codex reply is not JSON: %v\n%s", err, codex)
	}
	if codexReply.HookSpecificOutput == nil {
		t.Fatalf("Codex reply carries no hookSpecificOutput: %s", codex)
	}
	if codexReply.HookSpecificOutput.PermissionDecision != "deny" ||
		codexReply.HookSpecificOutput.HookEventName != "PreToolUse" {
		t.Fatalf("Codex deny malformed: %s", codex)
	}
	// Codex marks a hook errored when it returns a field the event does not
	// support, so Claude's own key must not ride along.
	if codexReply.Decision != nil {
		t.Fatalf("Codex reply carries Claude's decision key: %s", codex)
	}
	if !strings.Contains(codexReply.HookSpecificOutput.PermissionDecisionReason, "forbidden in") ||
		!strings.Contains(codexReply.HookSpecificOutput.PermissionDecisionReason, "steer hook: marker-hook") {
		t.Fatalf("Codex reason lost the guard's reason or the footer: %s", codex)
	}

	pi := runMasterWithArgs(t, payload, "--harness", "pi")
	var piReply struct {
		Block         bool   `json:"block"`
		Reason        string `json:"reason"`
		SystemMessage string `json:"systemMessage"`
	}
	if err := json.Unmarshal([]byte(pi), &piReply); err != nil {
		t.Fatalf("Pi reply is not JSON: %v\n%s", err, pi)
	}
	if !piReply.Block || !strings.Contains(piReply.Reason, "forbidden in") ||
		!strings.Contains(piReply.Reason, "steer hook: marker-hook") {
		t.Fatalf("Pi deny lost its block, reason, or footer: %s", pi)
	}
	if piReply.SystemMessage != "marker hook blocked a change" {
		t.Fatalf("Pi deny lost its systemMessage: %s", pi)
	}
}

func TestRuntimeAllowIsSilentOnEveryHarness(t *testing.T) {
	withProjectTempDir(t)
	requirePython3(t)
	installGuard(t, "marker-hook", markerHookContent)

	payload := `{"tool_name":"Bash","tool_input":{"command":"echo fine"}}`
	if out := runMasterWithArgs(t, payload); out != "" {
		t.Fatalf("Claude allow printed %q", out)
	}
	if out := runMasterWithArgs(t, payload, "--harness", "codex"); out != "" {
		t.Fatalf("Codex allow printed %q", out)
	}
	if out := runMasterWithArgs(t, payload, "--harness", "pi"); out != "" {
		t.Fatalf("Pi allow printed %q", out)
	}
}

// An audit row carries the joins a scorer needs: which harness, which root
// session, which thread, which repository.
func TestRuntimeAuditCarriesTheJoins(t *testing.T) {
	tempDir := withProjectTempDir(t)
	requirePython3(t)
	installGuard(t, "marker-hook", markerHookContent)

	repo := filepath.Join(tempDir, "work")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	nested := filepath.Join(repo, "pkg")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}

	payload, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "apply_patch",
		"tool_input": map[string]any{
			"command": "*** Begin Patch\n*** Update File: pkg/a.py\n@@\n+FORBIDDEN\n*** End Patch",
		},
		"session_id": "root-session",
		"agent_id":   "subagent-thread",
		"cwd":        nested,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	runMasterWithArgs(t, string(payload), "--harness", "codex")

	rows := readAudit(t)
	if len(rows) != 1 {
		t.Fatalf("expected 1 audit row, got %d", len(rows))
	}
	want := map[string]string{
		"harness":     "codex",
		"session_id":  "root-session",
		"thread_id":   "subagent-thread",
		"tool_name":   "apply_patch",
		"file_path":   "pkg/a.py",
		"enforcement": "block",
		"hook_name":   "marker-hook",
		"snippet":     "FORBIDDEN",
	}
	for key, expected := range want {
		got, _ := rows[0][key].(string)
		if got != expected {
			t.Fatalf("audit %q = %q, want %q", key, got, expected)
		}
	}
	// The repository is resolved by walking up from the call's cwd, so a call
	// made in a subdirectory still joins to the repo root.
	gotRepo, _ := rows[0]["repository"].(string)
	resolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		resolved = repo
	}
	if gotRepo != repo && gotRepo != resolved {
		t.Fatalf("audit repository = %q, want %q", gotRepo, repo)
	}
	if ts, _ := rows[0]["timestamp"].(string); ts == "" {
		t.Fatalf("audit row has no timestamp")
	}
}

// The audit row's harness follows harness.Recorded: a Claude Code registration run
// by Copilot CLI, whose hooks carry harness.CopilotHookEnv, records copilot, and
// the variable names no other harness's work. The reply stays Claude Code's deny.
func TestRuntimeRecordsCopilotForAClaudeHookCopilotRuns(t *testing.T) {
	withProjectTempDir(t)
	requirePython3(t)
	installGuard(t, "marker-hook", markerHookContent)
	payload := `{"tool_name":"Bash","tool_input":{"command":"echo FORBIDDEN"},"session_id":"s"}`

	for i, c := range []struct {
		marker string
		args   []string
		want   string
	}{
		{"", nil, "claude-code"},
		{"1", nil, "copilot"},
		{"1", []string{"--harness", "claude-code"}, "copilot"},
		{"1", []string{"--harness", "codex"}, "codex"},
		{"1", []string{"--harness", "copilot"}, "copilot"},
	} {
		t.Setenv(harness.CopilotHookEnv, c.marker)
		out := runMasterWithArgs(t, payload, c.args...)
		var reply struct {
			HookSpecificOutput *struct {
				PermissionDecision string `json:"permissionDecision"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(out), &reply); err != nil || reply.HookSpecificOutput == nil ||
			reply.HookSpecificOutput.PermissionDecision != "deny" {
			t.Fatalf("marker %q args %v: reply %s is not a deny", c.marker, c.args, out)
		}
		rows := readAudit(t)
		if len(rows) != i+1 {
			t.Fatalf("marker %q args %v: %d audit rows, want %d", c.marker, c.args, len(rows), i+1)
		}
		if got, _ := rows[i]["harness"].(string); got != c.want {
			t.Fatalf("marker %q args %v: harness %q, want %q", c.marker, c.args, got, c.want)
		}
	}
}

// A linked worktree carries .git as a file. Its audit rows name the worktree
// root, beside the main checkout and nested inside it alike.
func TestRuntimeAuditNamesTheWorktree(t *testing.T) {
	tempDir := withProjectTempDir(t)
	requirePython3(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	installGuard(t, "marker-hook", markerHookContent)

	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	checkout := filepath.Join(tempDir, "main")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatalf("mkdir checkout: %v", err)
	}
	git(checkout, "init", "-q")
	git(checkout, "-c", "user.email=steer@example.com", "-c", "user.name=steer",
		"commit", "-q", "--allow-empty", "-m", "root")
	sibling := filepath.Join(tempDir, "sibling")
	nested := filepath.Join(checkout, ".claude", "worktrees", "nested")
	git(checkout, "worktree", "add", "-q", sibling)
	git(checkout, "worktree", "add", "-q", nested)

	worktrees := []string{sibling, nested}
	for _, worktree := range worktrees {
		payload, err := json.Marshal(map[string]any{
			"tool_name":  "Bash",
			"tool_input": map[string]any{"command": "FORBIDDEN"},
			"cwd":        worktree,
		})
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		runMasterWithArgs(t, string(payload))
	}

	rows := readAudit(t)
	if len(rows) != len(worktrees) {
		t.Fatalf("expected %d audit rows, got %d", len(worktrees), len(rows))
	}
	for i, worktree := range worktrees {
		got, _ := rows[i]["repository"].(string)
		if got != worktree {
			t.Errorf("audit repository = %q, want the worktree %q", got, worktree)
		}
	}
}
