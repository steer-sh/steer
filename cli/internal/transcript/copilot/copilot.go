// Package copilot reads Copilot CLI session transcripts: into normalized events
// for the report, and for the firing audit, what a session did after a guard
// denied a call and around a check.sh Stop block. A session is one events.jsonl
// file of typed events in the order Copilot emitted them.
package copilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/steer-sh/steer-cli/internal/transcript"
)

const (
	typeUserMessage      = "user.message"
	typeAssistantMessage = "assistant.message"
	typeToolStart        = "tool.execution_start"
	typeToolComplete     = "tool.execution_complete"
	typeHookEnd          = "hook.end"

	// hookAgentStop is the hook type Copilot records for a Stop hook, a Claude
	// Code project Stop hook included.
	hookAgentStop = "agentStop"
	decisionBlock = "block"
)

// SessionTranscript names the events.jsonl Copilot keeps for sessionID under its
// home on this machine. A PreToolUse payload carries the session id and no
// transcript path, so a guard row reaches its transcript through this. A task
// subagent's hooks send its agentId as the session id, and its events sit in its
// root's file, so an id that names no session directory names the file whose
// events carry it as their agentId. An id neither names is its own directory's path,
// unless a session file could not be read, which is the error.
func SessionTranscript(sessionID string) (string, error) {
	if sessionID == "" || sessionID == "." || sessionID == ".." || filepath.Base(sessionID) != sessionID {
		return "", fmt.Errorf("the row's session id %q names no Copilot session directory", sessionID)
	}
	root, err := Adapter{}.Root()
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, sessionID, eventsFile)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	thread, err := threadTranscript(root, sessionID)
	if thread != "" {
		return thread, nil
	}
	if err != nil {
		return "", fmt.Errorf("the Copilot session files did not all read while seeking subagent %s: %w", sessionID, err)
	}
	return path, nil
}

// threadFiles maps each subagent agentId under one session root to the session
// file that carries its events, for the session files stamped as they were read.
type threadFiles struct {
	stamps map[string]fileStamp
	files  map[string]string
	err    error
}

// fileStamp is a session file's size and modification time.
type fileStamp struct{ size, mod int64 }

var (
	threadMu    sync.Mutex
	threadIndex = map[string]*threadFiles{}
)

// threadTranscript is the session file under root whose events carry agentID, or
// "" with the first error that kept a file from being read. The index is read again
// when a session file is added, removed or changed, or when a read failed.
func threadTranscript(root, agentID string) (string, error) {
	stamps, statErr, err := sessionStamps(root)
	if err != nil {
		return "", err
	}
	threadMu.Lock()
	defer threadMu.Unlock()
	ix := threadIndex[root]
	if ix == nil || ix.err != nil || !maps.Equal(ix.stamps, stamps) {
		ix = indexThreads(stamps)
		threadIndex[root] = ix
	}
	if path := ix.files[agentID]; path != "" {
		return path, nil
	}
	return "", errors.Join(statErr, ix.err)
}

// sessionStamps stamps each session directory's events.jsonl under root, which it
// lists without opening one. statErr is the first session file that exists but
// could not be stat'd; err is a root that could not be listed.
func sessionStamps(root string) (stamps map[string]fileStamp, statErr, err error) {
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, err
	}
	stamps = map[string]fileStamp{}
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		path := filepath.Join(root, d.Name(), eventsFile)
		info, err := os.Stat(path)
		if err != nil {
			if !os.IsNotExist(err) && statErr == nil {
				statErr = err
			}
			continue
		}
		if info.Mode().IsRegular() {
			stamps[path] = fileStamp{info.Size(), info.ModTime().UnixNano()}
		}
	}
	return stamps, statErr, nil
}

func indexThreads(stamps map[string]fileStamp) *threadFiles {
	ix := &threadFiles{stamps: stamps, files: map[string]string{}}
	needle := []byte(`"agentId"`)
	for _, path := range slices.Sorted(maps.Keys(stamps)) {
		err := transcript.EachLine(path, func(raw []byte) bool {
			if bytes.Contains(raw, needle) {
				if e, ok := decode(raw); ok && e.AgentID != "" {
					if _, seen := ix.files[e.AgentID]; !seen {
						ix.files[e.AgentID] = path
					}
				}
			}
			return true
		})
		if err != nil && ix.err == nil {
			ix.err = err
		}
	}
	return ix
}

// event is one line of events.jsonl. AgentID is set on a subagent's events and
// absent on the main agent's.
type event struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Timestamp string          `json:"timestamp"`
	AgentID   string          `json:"agentId"`
	Data      json.RawMessage `json:"data"`
}

func decode(raw []byte) (event, bool) {
	var e event
	if json.Unmarshal(raw, &e) != nil || e.ID == "" {
		return e, false
	}
	return e, true
}

type userMessage struct {
	Content string `json:"content"`
	// Source, AgentAuthored and IsAutopilotContinuation mark a message a
	// program put in the user role: a skill, another agent, or autopilot.
	Source                  string `json:"source"`
	AgentAuthored           bool   `json:"agentAuthored"`
	IsAutopilotContinuation bool   `json:"isAutopilotContinuation"`
}

type toolRequest struct {
	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"`
	Arguments  json.RawMessage `json:"arguments"`
}

type assistantMessage struct {
	Content       string        `json:"content"`
	ReasoningText string        `json:"reasoningText"`
	ToolRequests  []toolRequest `json:"toolRequests"`
}

type toolExecution struct {
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Arguments  json.RawMessage `json:"arguments"`
	Success    bool            `json:"success"`
	Result     *struct {
		Content string `json:"content"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// text is a completion's output: the error a failed call carries, else its
// result.
func (t toolExecution) text() string {
	switch {
	case t.Error != nil:
		return t.Error.Message
	case t.Result != nil:
		return t.Result.Content
	}
	return ""
}

type hookEnd struct {
	HookType string          `json:"hookType"`
	Output   json.RawMessage `json:"output"`
}

// stopBlockReason returns the reason of a Stop hook that blocked, and whether e
// is one.
func stopBlockReason(e event) (string, bool) {
	if e.Type != typeHookEnd {
		return "", false
	}
	var h hookEnd
	if json.Unmarshal(e.Data, &h) != nil || h.HookType != hookAgentStop {
		return "", false
	}
	var out struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if json.Unmarshal(h.Output, &out) != nil || out.Decision != decisionBlock {
		return "", false
	}
	return out.Reason, true
}

// walk renders events as continuation steps. It remembers each call's tool name,
// because a completion names only the call, and the reason of the last Stop
// block, because Copilot hands that reason to the model as a user message.
type walk struct {
	names    map[string]string
	feedback string
}

// note records the tool names e declares.
func (w *walk) note(e event) {
	if w.names == nil {
		w.names = map[string]string{}
	}
	switch e.Type {
	case typeAssistantMessage:
		var m assistantMessage
		if json.Unmarshal(e.Data, &m) == nil {
			for _, r := range m.ToolRequests {
				w.names[r.ToolCallID] = r.Name
			}
		}
	case typeToolStart:
		var t toolExecution
		if json.Unmarshal(e.Data, &t) == nil && t.ToolName != "" {
			w.names[t.ToolCallID] = t.ToolName
		}
	}
}

// typed reports whether m is a message a person typed. A message repeating the
// last Stop block's reason is that hook's feedback, which Copilot delivers in the
// user role; reading it clears the reason. Another message leaves the reason
// pending, because no field records that the reason is the next message.
func (w *walk) typed(m userMessage) bool {
	if w.feedback != "" && m.Content == w.feedback {
		w.feedback = ""
		return false
	}
	return m.Source == "" && !m.AgentAuthored && !m.IsAutopilotContinuation
}

// steps renders e, and reports whether it is a message a person typed.
func (w *walk) steps(e event) ([]transcript.ContinuationStep, bool) {
	base := transcript.ContinuationStep{Timestamp: e.Timestamp, Entry: e.ID}
	switch e.Type {
	case typeUserMessage:
		var m userMessage
		if json.Unmarshal(e.Data, &m) != nil {
			return nil, false
		}
		// A Stop block's feedback is the block's own step already.
		if !w.typed(m) {
			return nil, false
		}
		base.Kind, base.Text = transcript.StepHumanTurn, m.Content
		return []transcript.ContinuationStep{base}, true
	case typeAssistantMessage:
		var m assistantMessage
		if json.Unmarshal(e.Data, &m) != nil {
			return nil, false
		}
		var steps []transcript.ContinuationStep
		if m.ReasoningText != "" {
			step := base
			step.Kind, step.Text = transcript.StepThinking, m.ReasoningText
			steps = append(steps, step)
		}
		if m.Content != "" {
			step := base
			step.Kind, step.Text = transcript.StepAssistantText, m.Content
			steps = append(steps, step)
		}
		for _, r := range m.ToolRequests {
			step := base
			step.Kind, step.Tool, step.ToolUseID = transcript.StepToolCall, r.Name, r.ToolCallID
			step.Target = callTarget(r.Arguments)
			steps = append(steps, step)
		}
		return steps, false
	case typeToolComplete:
		var t toolExecution
		if json.Unmarshal(e.Data, &t) != nil {
			return nil, false
		}
		base.Kind, base.Tool, base.ToolUseID = transcript.StepToolResult, w.names[t.ToolCallID], t.ToolCallID
		base.IsError, base.Text = !t.Success, t.text()
		return []transcript.ContinuationStep{base}, false
	case typeHookEnd:
		reason, ok := stopBlockReason(e)
		if !ok {
			return nil, false
		}
		w.feedback = reason
		base.Kind, base.Text = transcript.StepHookFeedback, reason
		return []transcript.ContinuationStep{base}, false
	}
	return nil, false
}

// callTarget extracts what a call acted on: a shell command or a path from an
// argument object, or the first file a patch names.
func callTarget(raw json.RawMessage) string {
	var args struct {
		Command string `json:"command"`
		Path    string `json:"path"`
	}
	if json.Unmarshal(raw, &args) == nil {
		if args.Command != "" {
			return args.Command
		}
		return args.Path
	}
	var patch string
	if json.Unmarshal(raw, &patch) != nil {
		return ""
	}
	for _, line := range strings.Split(patch, "\n") {
		if rest, ok := strings.CutPrefix(line, "*** "); ok {
			if _, path, ok := strings.Cut(rest, " File: "); ok {
				return path
			}
		}
	}
	return ""
}
