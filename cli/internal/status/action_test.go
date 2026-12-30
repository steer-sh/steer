package status

import (
	"strings"
	"testing"

	"github.com/steer-sh/steer-cli/internal/cadence"
	"github.com/steer-sh/steer-cli/internal/checks"
	"github.com/steer-sh/steer-cli/internal/gate/mine"
)

func actionObs(occurred bool, eligible int) mine.Observation {
	return mine.Observation{
		Recurrence: mine.Recurrence{Occurred: occurred},
		Coverage:   mine.ObservationCoverage{After: map[string]any{"eligible": eligible}},
	}
}

func TestActionForUsesObservationFields(t *testing.T) {
	scope := &cadence.Scope{Version: 1, All: true}
	if got := ActionFor(actionObs(true, 10), scope, "instruction", nil); got != ActionInspect {
		t.Fatalf("recurrence action = %q", got)
	}
	if got := ActionFor(actionObs(false, 10), scope, "instruction", nil); got != ActionObserve {
		t.Fatalf("quiet action = %q", got)
	}
	if got := ActionFor(actionObs(false, 0), scope, "instruction", nil); got != ActionObserve {
		t.Fatalf("empty action = %q", got)
	}
	if got := ActionFor(actionObs(false, 10), nil, "instruction", nil); got != ActionRepair {
		t.Fatalf("legacy scope action = %q", got)
	}
}

func TestRecurrenceOutranksCoverage(t *testing.T) {
	obs := actionObs(true, 10)
	obs.Coverage.After["unknown_evidence"] = 2
	if got := ActionFor(obs, &cadence.Scope{Version: 1, All: true}, "instruction", nil); got != ActionInspect {
		t.Fatalf("action = %q", got)
	}
}

func TestMissingAuditIsRepairableCoverage(t *testing.T) {
	obs := actionObs(false, 10)
	obs.Firing = mine.FiringActivity{Applicable: true, LogPresent: false}
	if got := ActionFor(obs, &cadence.Scope{Version: 1, All: true}, "instruction", nil); got != ActionRepair {
		t.Fatalf("action = %q", got)
	}
}

func TestActionSentenceNamesObservationLimits(t *testing.T) {
	obs := actionObs(true, 10)
	obs.Firing = mine.FiringActivity{Applicable: true, LogPresent: true}
	if got := ActionSentence(obs, &cadence.Scope{Version: 1, All: true}, "instruction", nil); got == "" {
		t.Fatal("empty recurrence sentence")
	}
}

// Stopping the tracking removes no fix, so the phrase names the command that does,
// for the tier the record binds, and never claims the fix is still in place.
func TestRemovalPhraseNamesEachTiersRemovalCommand(t *testing.T) {
	cases := []struct {
		tier string
		a    *cadence.Artifact
		want string
	}{
		{"guard", &cadence.Artifact{ID: "no-bare-python", Scope: "global"},
			"stopping the tracking ends the measurement and removes no guard; to remove it, run: steer remove no-bare-python --scope global"},
		{"prose", &cadence.Artifact{ID: "config-path", Scope: "project"},
			"stopping the tracking ends the measurement and removes no rule; to remove it, run: steer rules remove config-path --scope project"},
		{"review", &cadence.Artifact{ID: "fp-sort", Scope: "global"},
			"stopping the tracking ends the measurement and removes no review prompt entry; to remove it, run: steer commit-gate addendum remove fp-sort --scope global"},
		{"check", &cadence.Artifact{ID: "no-count", Repo: "/w/steer"},
			"stopping the tracking ends the measurement and removes no check; to remove it, run: steer check remove no-count"},
		{"check", &cadence.Artifact{State: cadence.ArtifactUnbound},
			"stopping the tracking ends the measurement and removes no check"},
		{"check", nil, "stopping the tracking ends the measurement and removes nothing"},
	}
	for _, c := range cases {
		if got := RemovalPhrase(c.tier, c.a); got != c.want {
			t.Errorf("RemovalPhrase(%s, %+v)\n got %q\nwant %q", c.tier, c.a, got, c.want)
		}
	}
}

// Each artifact state reads as its own sentence, a project review entry that left HEAD
// says the commit gate no longer reads it, and a changed reviewed rule is not called
// "in place", since its detail can say it left the working tree. A check whose
// declaration uses the retired go-test binding names its replacement.
func TestArtifactPhraseNamesTheState(t *testing.T) {
	cases := []struct {
		tier string
		a    *cadence.Artifact
		want string
	}{
		{"instruction", &cadence.Artifact{ID: "config-path", Scope: "global", State: cadence.ArtifactAbsent},
			"the rule config-path is no longer installed (global)"},
		{"review", &cadence.Artifact{ID: "fp-sort", Scope: "project", State: cadence.ArtifactAbsent},
			"the review prompt entry fp-sort is not in the project's committed review prompt, so the commit gate does not read it"},
		{"check", &cadence.Artifact{ID: "no-count", Repo: "/w/steer", State: cadence.ArtifactChanged,
			Detail: "declared as go-test where this record registered script"},
			"the check no-count is declared as go-test where this record registered script"},
		{"check", &cadence.Artifact{ID: "no-count", Repo: "/w/steer", State: cadence.ArtifactAbsent, Detail: checks.RetiredReason("no-count")},
			"the check no-count is declared in /w/steer, but " + checks.RetiredReason("no-count")},
		{"check", &cadence.Artifact{ID: "no-count", Repo: "/w/steer", State: cadence.ArtifactPresent, Detail: cadence.DetectorMoved},
			"the check no-count is declared as recorded; its detector digest differs from the one this record registered, " +
				"and the record goes on following the check"},
		{"guard", &cadence.Artifact{ID: "g", Scope: "project", Repo: "/w/other", State: cadence.ArtifactElsewhere},
			"the guard g belongs to /w/other, which this reading does not inspect"},
		{"guard", &cadence.Artifact{ID: "g", Scope: "global", State: cadence.ArtifactPresent, Removed: "2026-02-01T00:00:00.000000000Z"},
			"the guard g is in place as recorded; the archive records a removal of it at 2026-02-01T00:00:00.000000000Z, " +
				"after this record was registered, so check whether the guard was out of place during this record's window"},
		{"reviewed", &cadence.Artifact{ID: "cfg", Scope: "project", State: cadence.ArtifactChanged,
			Detail: "it is removed from the working tree"},
			"the reviewed rule cfg is changed: it is removed from the working tree"},
		{"check", nil, ""},
	}
	for _, c := range cases {
		if got := ArtifactPhrase(c.tier, c.a); got != c.want {
			t.Errorf("ArtifactPhrase(%s, %+v)\n got %q\nwant %q", c.tier, c.a, got, c.want)
		}
	}
}

// A reworded rule, or a check id rebound to another kind, asks for a repair and names
// the re-baseline command. A check whose detector was edited does not.
func TestADriftedFixAsksForANewBaseline(t *testing.T) {
	scope := &cadence.Scope{Version: 1, All: true}
	obs := actionObs(false, 10)
	drifted := &cadence.Artifact{ID: "my-fix", State: cadence.ArtifactChanged}

	if got := ActionFor(obs, scope, "instruction", drifted); got != ActionRepair {
		t.Errorf("reworded rule action = %q, want %q", got, ActionRepair)
	}
	if got := ActionFor(obs, scope, "check", drifted); got != ActionRepair {
		t.Errorf("rebound check action = %q, want %q", got, ActionRepair)
	}
	edited := &cadence.Artifact{ID: "my-fix", State: cadence.ArtifactPresent, Detail: cadence.DetectorMoved}
	if got := ActionFor(obs, scope, "check", edited); got != ActionObserve {
		t.Errorf("edited detector action = %q, want %q", got, ActionObserve)
	}
	if got := ActionFor(obs, scope, "instruction", &cadence.Artifact{ID: "my-fix", State: cadence.ArtifactPresent}); got != ActionObserve {
		t.Errorf("present artifact action = %q, want %q", got, ActionObserve)
	}
	sentence := ActionSentence(obs, scope, "instruction", drifted)
	if !strings.Contains(sentence, "steer fix register --supersedes") {
		t.Errorf("the sentence names no re-baseline command:\n%s", sentence)
	}
	if !strings.Contains(sentence, "earlier text") {
		t.Errorf("the sentence does not say which text the counts describe:\n%s", sentence)
	}
	if got := ActionSentence(obs, scope, "check", drifted); !strings.Contains(got, "runs of both checks") {
		t.Errorf("a rebound check's sentence does not say its window mixes two checks:\n%s", got)
	}
	if got := ActionSentence(obs, scope, "check", edited); strings.Contains(got, "--supersedes") {
		t.Errorf("an edited detector must not be sent to re-baseline:\n%s", got)
	}
}

// An observed escape is a fact about the work. Filing it under a repair to the
// record's baseline hides it, so recurrence outranks drift.
func TestRecurrenceOutranksDrift(t *testing.T) {
	drifted := &cadence.Artifact{ID: "my-fix", State: cadence.ArtifactChanged}
	got := ActionFor(actionObs(true, 10), &cadence.Scope{Version: 1, All: true}, "instruction", drifted)
	if got != ActionInspect {
		t.Fatalf("action = %q, want %q", got, ActionInspect)
	}
}

// A check whose id now names another check names no remove command: running it
// would remove a check the record never tracked.
func TestRemovalPhraseNamesNoCommandForARetargetedCheck(t *testing.T) {
	rebound := &cadence.Artifact{ID: "no-count", State: cadence.ArtifactChanged,
		Detail: "declared as script a.sh where this record registered script b.sh"}
	if got := RemovalPhrase("check", rebound); strings.Contains(got, "steer check remove") || !strings.Contains(got, "another check") {
		t.Fatalf("RemovalPhrase = %q; want no remove command", got)
	}
	present := &cadence.Artifact{ID: "no-count", State: cadence.ArtifactPresent, Detail: cadence.DetectorMoved}
	if got := RemovalPhrase("check", present); !strings.Contains(got, "steer check remove no-count") {
		t.Fatalf("RemovalPhrase = %q; want the remove command for the check the record follows", got)
	}
}

// A changed reviewed rule's sentence follows what changed: a working tree that HEAD
// does not match asks for the commit, a removed review section names no re-baseline
// (registration refuses it), a changed review section names the section, and changed
// text keeps the text sentence.
func TestAChangedReviewedRuleNamesWhatChanged(t *testing.T) {
	scope := &cadence.Scope{Version: 1, All: true}
	obs := actionObs(false, 10)
	for _, c := range []struct {
		detail string
		want   string
		not    string
	}{
		{cadence.DiffersAtHead, "brings HEAD to the working tree's state", "--supersedes"},
		{cadence.MissingAtHead, "brings HEAD to the working tree's state", "--supersedes"},
		{cadence.RemovedAtHead, "brings HEAD to the working tree's state", "read these counts"},
		{cadence.NoReviewSection, "is no longer a reviewed rule", "--supersedes"},
		{"its review paths are a/, not the b/ this record measured", "review section differs", "text differs"},
		{cadence.AheadOfHead, "brings HEAD to the working tree's state", "--supersedes"},
		{"", "text differs", "review section"},
	} {
		a := &cadence.Artifact{ID: "cfg", Scope: "project", State: cadence.ArtifactChanged, Detail: c.detail}
		got := ActionSentence(obs, scope, "reviewed", a)
		if !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
			t.Errorf("detail %q: sentence = %q, want %q without %q", c.detail, got, c.want, c.not)
		}
	}
}

// TestUnitNameSaysEachStoredUnitInTheReadersWords checks the display word for each
// unit a corpus counts by, and for a unit no corpus names.
func TestUnitNameSaysEachStoredUnitInTheReadersWords(t *testing.T) {
	for _, tc := range []struct {
		unit string
		n    int
		want string
	}{
		{mine.UnitChain, 2, "review sequences"},
		{mine.UnitBranch, 1, "branch review"},
		{mine.UnitBranch, 3, "branch reviews"},
		{mine.UnitSession, 2, "agent sessions"},
		{"made-up", 2, "items"},
	} {
		if got := UnitName(tc.unit, tc.n); got != tc.want {
			t.Errorf("UnitName(%q, %d) = %q, want %q", tc.unit, tc.n, got, tc.want)
		}
	}
}
