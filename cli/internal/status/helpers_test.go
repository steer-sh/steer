package status

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/steer-sh/steer-cli/internal/builtinguard/policy"
	"github.com/steer-sh/steer-cli/internal/gate/mine"
	"github.com/steer-sh/steer-cli/internal/harness"
)

// The firing count telemetry reports counts blocks: a sleeping guard's pass is
// left out, and a line it cannot read still counts, as every line did before.
func TestCountBlockRowsLeavesOutASleepingGuardsPasses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "steer-audit.jsonl")
	rows := `{"hook_name":"g","enforcement":"block"}` + "\n" +
		`{"hook_name":"g","enforcement":"slept"}` + "\n" +
		`{"hook_name":"g"}` + "\n" + "not json\n\n"
	if err := os.WriteFile(path, []byte(rows), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := countBlockRows(path); got != 3 {
		t.Errorf("countBlockRows = %d, want 3", got)
	}
}

// A guard Steer ships whose blocks stay out of the firing audit adds nothing to
// the firing counts, in the audit log nor in the evidence, so a report reads no
// audit work from them.
func TestFiringCountsLeaveOutAnUnauditedBuiltInGuard(t *testing.T) {
	gate := policy.BeforePR.HookName
	path := filepath.Join(t.TempDir(), "steer-audit.jsonl")
	rows := `{"hook_name":"` + gate + `","enforcement":"block"}` + "\n" + `{"hook_name":"g","enforcement":"block"}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := countBlockRows(path); got != 1 {
		t.Errorf("countBlockRows = %d, want 1", got)
	}
	ev := mine.EvidenceSet{Firings: []mine.Firing{
		{HookID: gate, Harness: string(harness.ClaudeCode)},
		{HookID: "g", Harness: string(harness.ClaudeCode)},
	}}
	tel := telemetry(ev, nil)
	if tel.AuditFirings != 1 {
		t.Errorf("audit_firings = %d, want 1", tel.AuditFirings)
	}
	for _, row := range tel.Harnesses {
		if row.Harness == string(harness.ClaudeCode) && row.Firings != 1 {
			t.Errorf("claude-code firings = %d, want 1", row.Firings)
		}
	}
}
