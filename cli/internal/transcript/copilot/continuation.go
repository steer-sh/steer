package copilot

import (
	"encoding/json"
	"fmt"

	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/transcript"
)

// Continuation returns what the session did after a guard denied one call: the
// tool.execution_complete carrying toolCallID, and the same agent's events after
// it in file order until a person speaks to the main agent. Copilot writes a denied call's
// completion with the hook's reason as its error.
func Continuation(path, toolCallID string, budget transcript.ContinuationBudget) (transcript.Continuation, error) {
	budget = budget.WithDefaults()
	out := transcript.Continuation{
		Harness:     harness.Copilot,
		Granularity: transcript.JoinUnavailable,
		Anchors: transcript.ContinuationAnchors{
			TranscriptPath: path,
			CallID:         toolCallID,
		},
	}
	if toolCallID == "" {
		out.Reason = "the audit row carried no call identifier"
		return out, nil
	}
	// main follows the main agent while the reading walks a subagent, because a
	// person speaks only to the main agent and that ends every agent's reading.
	var w, main walk
	found, done := false, false
	agent := ""
	err := transcript.EachLine(path, func(raw []byte) bool {
		e, ok := decode(raw)
		if !ok {
			return true
		}
		if !found {
			w.note(e)
			if out.Anchors.BlockedCallEntry == "" && requests(e, toolCallID) {
				out.Anchors.BlockedCallEntry = e.ID
			}
			if !completes(e, toolCallID) {
				return true
			}
			found, agent = true, e.AgentID
			out.Granularity, out.Anchors.DenialEntry = transcript.JoinCall, e.ID
		} else if e.AgentID != agent {
			if e.AgentID != "" {
				return true
			}
			steps, human := main.steps(e)
			if human {
				out.Append(steps[0], budget)
				out.EndReason, done = transcript.EndHumanTurn, true
			}
			return !done
		} else {
			w.note(e)
		}
		steps, human := w.steps(e)
		for _, step := range steps {
			if done = out.Append(step, budget); done {
				break
			}
		}
		if human {
			out.EndReason, done = transcript.EndHumanTurn, true
		}
		return !done
	})
	if err != nil {
		return out, err
	}
	if !found {
		out.Reason = fmt.Sprintf("the transcript %s records no result for call %s", path, toolCallID)
		return out, nil
	}
	if out.EndReason == "" {
		out.EndReason = transcript.EndTranscript
	}
	return out, nil
}

// requests reports whether e is the assistant message that asked for call id.
func requests(e event, id string) bool {
	if e.Type != typeAssistantMessage {
		return false
	}
	var m assistantMessage
	if json.Unmarshal(e.Data, &m) != nil {
		return false
	}
	for _, r := range m.ToolRequests {
		if r.ToolCallID == id {
			return true
		}
	}
	return false
}

// completes reports whether e records the completion of call id.
func completes(e event, id string) bool {
	if e.Type != typeToolComplete {
		return false
	}
	var t toolExecution
	return json.Unmarshal(e.Data, &t) == nil && t.ToolCallID == id
}
