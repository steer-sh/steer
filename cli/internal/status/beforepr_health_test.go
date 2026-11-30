package status

import (
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/protection"
)

// HealthOf names a before-PR review gate that its setting expects and the store
// lacks or holds out of date, that an agent does not run, that Steer could not
// read, or that the store holds with the setting off while a harness is set up. Off
// with no guard or no set-up harness, on, and not set up read as no issue. A foreign
// guard under its id gets no repair, which bin install refuses.
func TestHealthNamesABrokenBeforePRGate(t *testing.T) {
	for _, tc := range []struct {
		reading ProtectionReading
		title   string
		fix     string
	}{
		{ProtectionReading{State: ProtectionOff, Store: protection.StoreAbsent}, "", ""},
		{ProtectionReading{State: ProtectionOn, Store: protection.StoreCurrent}, "", ""},
		{ProtectionReading{State: ProtectionNotSetUp, Store: protection.StoreCurrent}, "", ""},
		{ProtectionReading{State: ProtectionMissing, Store: protection.StoreAbsent},
			"The before-PR review gate is on but not installed", ProtectionRepair},
		{ProtectionReading{State: ProtectionOutdated, Store: protection.StoreOutdated},
			"The before-PR review gate is out of date", ProtectionRepair},
		{ProtectionReading{State: ProtectionNotRunning, Store: protection.StoreCurrent, Reason: reasonUnapproved},
			"The before-PR review gate is installed but an agent does not run it", notRunningFix(reasonUnapproved)},
		{ProtectionReading{State: ProtectionUnknown, Error: "bad config"},
			"Steer could not check the before-PR review gate", ""},
		{ProtectionReading{State: ProtectionMissing, Store: protection.StoreForeign},
			"The before-PR review gate is on but not installed", ""},
		{ProtectionReading{State: ProtectionOff, Store: protection.StoreCurrent, SetUp: true},
			"The before-PR review gate is off but still installed", ProtectionRepair},
		{ProtectionReading{State: ProtectionOff, Store: protection.StoreOutdated, SetUp: true},
			"The before-PR review gate is off but still installed", ProtectionRepair},
		{ProtectionReading{State: ProtectionOff, Store: protection.StoreCurrent}, "", ""},
	} {
		s := healthyFixture()
		s.Posture.BeforePR = tc.reading
		var named []Issue
		for _, issue := range HealthOf(s, availableProbe()).Issues {
			if strings.Contains(strings.ToLower(issue.Title), "before-pr") {
				named = append(named, issue)
			}
		}
		if tc.title == "" {
			if len(named) != 0 {
				t.Errorf("%s/%s: issues %+v, want none", tc.reading.State, tc.reading.Store, named)
			}
			continue
		}
		if len(named) != 1 || named[0].Title != tc.title || named[0].Fix != tc.fix {
			t.Errorf("%s/%s: issues %+v, want %q with fix %q", tc.reading.State, tc.reading.Store, named, tc.title, tc.fix)
		}
	}
}

// An outdated gate folds into the stale runners' install issue, as self-protection
// does, so bin install is named once.
func TestStaleRunnerIssueFoldsAnOutdatedBeforePRGate(t *testing.T) {
	s := healthyFixture()
	s.Posture.Builds = Builds{Running: BuildIdentity{Version: "0.1.6", Commit: "c"}, Hooks: BuildIdentity{Version: "0.1.5", Commit: "b"}}
	s.Posture.Masters[0].State = MasterStale
	s.Posture.BeforePR = ProtectionReading{State: ProtectionOutdated, Store: protection.StoreOutdated}
	var titles, details []string
	for _, issue := range HealthOf(s, availableProbe()).Issues {
		titles = append(titles, issue.Title)
		details = append(details, issue.Detail...)
	}
	if !strings.Contains(strings.Join(details, "\n"), "Out of date: Codex global guard runner; the before-PR review gate") {
		t.Errorf("the install issue does not name the gate: %q", details)
	}
	for _, title := range titles {
		if strings.Contains(title, "before-PR review gate is out of date") {
			t.Errorf("the outdated gate is named twice: %q", titles)
		}
	}
}
