package copilot

import (
	"fmt"

	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/transcript"
)

// StopBlock reads the task around one check block in a Copilot session: the
// main agent's events since the last message a person typed before the agentStop
// hook.end whose block reason carries line, and its events after that entry
// until a person speaks. Copilot then delivers the reason as a user message,
// which the reading leaves out because the block's own step carries it. The scan
// runs to the end of the file so Matches counts every block carrying line.
func StopBlock(path, line string, budget transcript.ContinuationBudget) (transcript.StopBlockReading, error) {
	budget = budget.WithDefaults()
	out := transcript.StopBlockReading{Continuation: transcript.Continuation{
		Harness:     harness.Copilot,
		Granularity: transcript.JoinUnavailable,
		Anchors:     transcript.ContinuationAnchors{TranscriptPath: path},
	}}
	if line == "" {
		out.Reason = "the run recorded no reason line to find its block by"
		return out, nil
	}
	var w walk
	var context []transcript.ContinuationStep
	found, done := false, false
	err := transcript.EachLine(path, func(raw []byte) bool {
		e, ok := decode(raw)
		// Steer's Stop runner answers the main agent's Stop alone.
		if !ok || e.AgentID != "" {
			return true
		}
		w.note(e)
		reason, isBlock := stopBlockReason(e)
		carries := isBlock && transcript.HasLine(reason, line)
		if carries {
			out.Matches++
		}
		if done {
			return true
		}
		steps, human := w.steps(e)
		switch {
		case !found && carries:
			found = true
			out.Granularity, out.Anchors.DenialEntry = transcript.JoinEntry, e.ID
		case !found:
			if human {
				context = nil
			}
			context = append(context, steps...)
			return true
		case human:
			out.EndReason, done = transcript.EndHumanTurn, true
			return true
		}
		for _, step := range steps {
			if done = out.Append(step, budget); done {
				break
			}
		}
		return true
	})
	if err != nil {
		return out, err
	}
	if !found {
		out.Reason = fmt.Sprintf("the transcript %s records no agentStop block carrying %q", path, line)
		return out, nil
	}
	out.Context, out.ContextOmitted = transcript.KeepContext(context, budget)
	if out.EndReason == "" {
		out.EndReason = transcript.EndTranscript
	}
	return out, nil
}
