package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/status"
)

// Diagnostics runs a fixed set of checks and shows what they found, plus the
// history this machine holds. It does not read the whole system, so a clean
// screen says these checks found nothing rather than that everything works.

// viewDiagnostics is the read-only panel: the issues these checks detect, the
// history on this machine, and the technical block behind t. A fact another panel
// acts on lives on that panel: the waiting review outcomes on Arming, and the
// repository's checks and their last run on Fixes.
func (m *Model) viewDiagnostics() string {
	width := m.bodyWidth()
	out := m.title("Diagnostics — what these checks found")

	out += section("Issues detected")
	issues := m.diagnosticIssues()
	if len(issues) == 0 {
		out += wrapTo(dim("No issues detected by these checks."), "  ", width)
	}
	for _, issue := range issues {
		out += wrapTo(warn(issue.headline), "  ", width)
		out += wrapTo(issue.detail, "    ", width)
	}

	out += section("History on this machine")
	for _, line := range m.historyLines() {
		out += wrapTo(fmt.Sprintf("%6s  %s", line.value, secondary(line.label)), "  ", width)
	}
	out += wrapTo(dim("Counts recorded on this machine; the history may be incomplete."), "  ", width)

	if !m.technical {
		return out + section("Technical details") +
			wrapTo(dim("press t to show storage paths, runner versions and how the "+
				"evidence was produced"), "  ", width)
	}
	return out + section("Technical details") + m.technicalLines(width)
}

// diagnosticsKey answers t, which opens and closes the technical block. The panel
// selects no row, so t is the only key it owns.
func (m *Model) diagnosticsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "t":
		m.technical = !m.technical
	case "up", "k":
		m.bodyOffset--
	case "down", "j":
		m.bodyOffset++
	case "pgup":
		m.bodyOffset -= max(1, m.bodyBudget()-3)
	case "pgdown":
		m.bodyOffset += max(1, m.bodyBudget()-3)
	case "home":
		m.bodyOffset = 0
	case "end":
		m.bodyOffset = m.bodyMax
	}
	m.bodyOffset = max(0, min(m.bodyOffset, m.bodyMax))
	return m, nil
}

// diagnosticIssue is one detected limitation: what it is, and where to repair it.
type diagnosticIssue struct {
	headline string
	detail   string
}

// diagnosticIssues are the concrete problems these checks find. Each names its
// consequence and the panel that repairs it, so no issue leaves the reader to
// work out where to go.
func (m *Model) diagnosticIssues() []diagnosticIssue {
	out := m.checkIssues()
	if path := m.snap.LegacyTeamLockfile; path != "" {
		fix := status.LegacyLockfileFix
		out = append(out, diagnosticIssue{
			headline: status.LegacyLockfileTitle(path),
			detail:   status.LegacyLockfileWhy + " " + strings.ToUpper(fix[:1]) + fix[1:] + ".",
		})
	}
	masters := m.snap.Posture.Masters
	for _, master := range masters {
		if !master.Stale() {
			continue
		}
		agent := status.HarnessLabel(master.Harness)
		where := "The guard runner for " + agent + " in " + scopeReach(master.Scope)
		repair := status.StaleRepairOf(m.snap, master.Scope)
		if repair.Kind == status.StaleUnjudged {
			out = append(out, diagnosticIssue{
				headline: where + " differs from this dashboard's build",
				detail: "This dashboard runs an older build than the hooks, so it cannot judge what " +
					"they run, and a rebuild from it writes an older runtime than the hooks' build. Read it " +
					"through the executable the hooks run: " + repair.Fix,
			})
			continue
		}
		detail := "It was written by another Steer build than this dashboard's, or carries " +
			"no version at all, so it does not run this build's guard runtime."
		switch {
		case repair.Kind == status.StaleInstall && repair.Plugin:
			detail += " A plugin copy runs a newer release than the hooks, and its install " +
				"rebuilds the runner too; run: " + repair.Fix
		case repair.Kind == status.StaleInstall &&
			m.snap.Posture.Builds.CLIToHooks() != status.BuildNewer:
			detail += " No version order relates this build to the hooks' build. Install only if " +
				"this build should replace theirs, which rebuilds the runner too; run: " + repair.Fix
		case repair.Kind == status.StaleInstall:
			detail += " The install rebuilds it as well as the executable the hooks run; run: " + repair.Fix
		case master.Scope == m.scope:
			detail += " Open Fixes and run the maintenance action under Maintenance needed."
		default:
			detail += " The Fixes action rebuilds this dashboard's scope only; for this one, run: " +
				repair.Fix
		}
		out = append(out, diagnosticIssue{headline: where + " is out of date", detail: detail})
	}
	for _, master := range m.snap.Posture.Masters {
		if !master.Detached() || master.Unarmed() {
			continue
		}
		agent := status.HarnessLabel(master.Harness)
		detail := "Guard files are installed, and " + agent + " registers no runner for " +
			"them, so no guard blocks anything there while the rules still name them. This " +
			"happens in a fresh clone of a repository whose guards were committed."
		if master.StoreSourcesDrifted() {
			// Sync refuses a store whose runner does not carry its guards, so
			// naming sync alone would send the reader into that refusal.
			detail += " The runner built from these guard files does not carry " +
				strings.Join(master.StoreSources.Drifted(), ", ") +
				" as its guard file and rule now hold it, and registering it would be refused. Read the guard " +
				"file, then run: " + status.DetachedRepair(masters, master.Scope) +
				", which rebuilds and registers in one operation."
		} else if master.Scope == m.scope {
			detail += " Open Fixes and run the maintenance action under Maintenance needed."
		} else {
			detail += " The Fixes action syncs this dashboard's scope only; for this one, run: " +
				status.DetachedRepair(masters, master.Scope)
		}
		out = append(out, diagnosticIssue{
			headline: agent + " runs none of the guards in " + scopeReach(master.Scope),
			detail:   detail,
		})
	}
	for _, master := range m.snap.Posture.Masters {
		if !master.SourcesDrifted() {
			continue
		}
		agent := status.HarnessLabel(master.Harness)
		if master.Sources.StampsOnly() {
			out = append(out, diagnosticIssue{
				headline: "The guard runner for " + agent + " in " + scopeReach(master.Scope) +
					" reports an old rule or identity for a guard",
				detail: "The runner carries each guard's current source, but the manifest " +
					"changed a guard's rule or identity after the runner was built, so a " +
					"block records the old one in the audit log. For this one, run: " + status.RebuildRepair(masters, master.Scope),
			})
			continue
		}
		detail := "A guard file was edited, and the runner still carries the " +
			"source it was built with, so the edit changes nothing the agent runs. " +
			"Rebuilding publishes the guard files; it does not establish that they " +
			"hold the version you want. Check the guard file first."
		detail += " For this one, run: " + status.RebuildRepair(masters, master.Scope)
		out = append(out, diagnosticIssue{
			headline: "The guard runner for " + agent + " in " + scopeReach(master.Scope) +
				" runs different source than the guard file holds",
			detail: detail,
		})
	}
	for _, master := range m.snap.Posture.Masters {
		if !master.RunnerUnapproved() {
			continue
		}
		agent := status.HarnessLabel(master.Harness)
		headline := agent + " has not approved the guard runner in " + scopeReach(master.Scope)
		cause := agent + " runs no hook it has not approved"
		if harness.ID(master.Harness) == harness.Pi {
			headline = "Pi is not running the guard runner in " + scopeReach(master.Scope)
			cause = status.TrustPhrase(master.Harness, master.Trust)
			cause = strings.ToUpper(cause[:1]) + cause[1:]
		}
		repair := "Restart " + agent + " and approve the definitions in /hooks."
		if step, ok := status.TrustStep(master.Harness, master.Trust, ""); ok && step.Fix != "" {
			repair = strings.ToUpper(step.Fix[:1]) + step.Fix[1:] + "."
		}
		out = append(out, diagnosticIssue{
			headline: headline,
			detail: cause + ", so no guard runs there, while the rules it reads still " +
				"name them. " + repair,
		})
	}
	for _, r := range m.snap.Posture.Rules {
		if !r.NeedsSync() {
			continue
		}
		agent := status.HarnessLabel(r.Harness)
		detail := status.RulesPhrase(r) + ". The agent reads only the rules in that file, " +
			"so a fix that rests on a missing rule is not in effect."
		switch {
		case r.State != status.RulesDrifted:
		case r.Scope == m.scope:
			detail += " Open Fixes and run the maintenance action under Maintenance needed."
		default:
			detail += " The Fixes action syncs this dashboard's scope only; for this one, run: " +
				status.RulesRepair(m.snap.Posture.Rules, masters, r.Scope)
		}
		out = append(out, diagnosticIssue{
			headline: "The rules " + agent + " reads in " + scopeReach(r.Scope) +
				" do not match Steer's",
			detail: detail,
		})
	}
	return out
}

// checkIssues are the open steps in this repository's check tier. A repository
// this machine has not adopted asks for none but the replacement of a retired
// go-test declaration: adoption trusts its committers, so declining it is a
// choice, and Fixes names the state on the repository row. A stale proof is named with its repair as status.StaleCheckIssue phrases it.
func (m *Model) checkIssues() []diagnosticIssue {
	c := m.snap.Checks
	if c.Repo == "" {
		return nil
	}
	var out []diagnosticIssue
	for _, row := range c.Checks {
		if issue, ok := status.RetiredCheckIssue(row); ok {
			out = append(out, diagnosticIssue{
				headline: issue.Title,
				detail:   strings.Join(issue.Detail, " ") + " Run: " + issue.Fix,
			})
		}
	}
	if !c.Adopted {
		return out
	}
	if !c.Armed() {
		out = append(out, diagnosticIssue{
			headline: "No agent runs this repository's checks at the end of a turn",
			detail: "The checks declared here run only when one is registered to run them. " +
				"Open Arming and press enter on a check runner row, or run: " +
				"steer check install --harness claude-code|codex|pi|copilot",
		})
	}
	for _, a := range c.Runner {
		step, ok := status.RunnerTimeoutStep(a)
		if !ok {
			continue
		}
		out = append(out, diagnosticIssue{
			headline: status.HarnessLabel(a.Harness) + " in " + scopeReach(a.Scope) + ": " + step.Title,
			detail:   "A run stopped part way through reports no result at all. Run: " + step.Fix,
		})
	}
	for _, row := range c.Checks {
		if _, retired := status.RetiredCheckIssue(row); retired {
			continue
		}
		if issue, ok := status.StaleCheckIssue(row); ok {
			out = append(out, diagnosticIssue{
				headline: issue.Title,
				detail: strings.Join(issue.Detail, " ") +
					" Open Fixes and press enter on its row, or run: " + issue.Fix,
			})
			continue
		}
		if row.Validation != status.ValidationNone {
			continue
		}
		out = append(out, diagnosticIssue{
			headline: "The check " + row.ID + " has no passing validation on this machine",
			detail: "Nothing here shows it fails on the problem it names, so a passing run " +
				"proves nothing about it. Open Fixes and press enter on its row, or run: " +
				"steer check test " + row.ID,
		})
	}
	if r := c.LatestRun; r != nil && r.IntegrationFailure {
		issue := diagnosticIssue{
			headline: "The last run exited zero with incomplete verification",
			detail:   "A declared check reported a nonpassing result. Open Fixes to inspect its result and restore passing verification.",
		}
		if len(r.Missing) > 0 {
			issue.detail = "These declared checks had no execution record: " +
				strings.Join(r.Missing, ", ") + ". Add their managed executor lines to check.sh. Inspect any other nonpassing results in Fixes."
		}
		out = append(out, issue)
	}
	return out
}

// historyLine is one stored count with the noun it counts.
type historyLine struct{ label, value string }

// historyLines are the corpora this machine holds, each counted once and named by
// what one row IS. The counts print in normal text: a stored row proves something
// was recorded, never that it is current, complete or correct, so coloring one
// green would make a health claim off a line count.
func (m *Model) historyLines() []historyLine {
	t := m.snap.Telemetry
	lines := []historyLine{
		{"review sequences", fmt.Sprint(t.ReviewChains)},
		{"agent sessions", fmt.Sprint(t.SessionSnapshots)},
		{"guard blocks", fmt.Sprint(t.AuditFirings)},
	}
	for i := range lines {
		if lines[i].value == "0" {
			lines[i].value = dim("none recorded here")
		}
	}
	return lines
}

// technicalLines hold what supports inspection and repair: where each corpus is
// stored, the runner versions, how the evidence was produced, and where the
// guards live. The Reviewer
// panel owns the settings themselves, so none is repeated here.
func (m *Model) technicalLines(width int) string {
	out := ""
	for _, c := range m.snap.Corpora {
		state := "absent on this machine"
		if c.Present {
			state = fmt.Sprintf("%d rows", c.Size)
		}
		out += wrapTo(fmt.Sprintf("%-22s %s", c.Corpus, state), "   ", width)
		if c.Path != "" {
			out += wrapTo(dim(c.Path), "     ", width)
		}
	}
	for _, master := range m.snap.Posture.Masters {
		phrase := status.MasterPhrase(m.snap.Posture.Masters, master)
		if phrase == "" {
			continue
		}
		label := status.HarnessLabel(master.Harness) + " " + master.Scope
		if trust := status.RunnerTrustPhrase(master); trust != "" {
			phrase += "; " + trust
		}
		if src := status.MasterSourcePhrase(master); src != "" {
			phrase += "; " + src
		}
		if master.Stale() || master.Detached() || master.RunnerUnapproved() ||
			master.SourcesDrifted() || master.StoreSourcesDrifted() {
			out += wrapTo(fmt.Sprintf("%-22s %s", label, warn(phrase)), "   ", width)
			continue
		}
		out += wrapTo(fmt.Sprintf("%-22s %s", label,
			"guard runner matches this Steer — "+phrase), "   ", width)
	}
	out += wrapTo(fmt.Sprintf("%-22s %s", "reviewer", m.snap.Posture.Reviewer), "   ", width)
	out += wrapTo(fmt.Sprintf("%-22s %s", "how evidence was made",
		m.snap.Posture.Instrument), "   ", width)
	out += wrapTo(fmt.Sprintf("%-22s %s", "guard files ("+m.scope+")", dim(m.guardStorePath())), "   ", width)
	out += wrapTo(fmt.Sprintf("%-22s %s", "decision log", dim(m.snap.Posture.Ledger)), "   ", width)
	return out
}
