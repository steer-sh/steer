package harvests

import (
	"testing"

	"github.com/steer-sh/steer-cli/internal/harness"
)

// The resolver stamps no-reader on a row whose harness lacks
// Capabilities.LedgerHarvest and joins every other row against All's ledgers, so
// All must hold one harvest per harness that declares the capability.
func TestAllHasOneHarvestPerLedgerHarvestHarness(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	want := 0
	for _, h := range harness.All() {
		if h.Capabilities.LedgerHarvest {
			want++
		}
	}
	if got := len(All()); got != want {
		t.Fatalf("All returned %d harvests; %d harnesses declare LedgerHarvest", got, want)
	}
}
