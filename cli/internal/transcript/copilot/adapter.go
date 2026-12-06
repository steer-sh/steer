package copilot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/transcript"
)

// Adapter reads Copilot CLI's session-state tree into normalized events.
type Adapter struct{}

func New() Adapter { return Adapter{} }

func (Adapter) Harness() harness.ID { return harness.Copilot }

// instrument is this adapter's normalization identity, pinned by
// TestInstrumentMatchesFixtureReplay. Bump it when that test fails.
const instrument = "copilot:d2e8325d"

func (Adapter) Instrument() string { return instrument }

const (
	typeSessionStart   = "session.start"
	typeContextChanged = "session.context_changed"

	// eventsFile is the transcript inside a root session's directory, which also
	// holds workspace state, checkpoints and locks.
	eventsFile = "events.jsonl"
)

// Root returns session-state under Copilot's home.
func (Adapter) Root() (string, error) {
	h, ok := harness.Get(harness.Copilot)
	if !ok {
		return "", os.ErrNotExist
	}
	home, err := h.ConfigDir(harness.GlobalScope, "")
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "session-state"), nil
}

// Discover lists each root session directory's events.jsonl. A subagent writes
// into its root's file, so every file is one root session.
func (Adapter) Discover(root string, f transcript.Filter) ([]transcript.Session, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	keep := f.Selector()
	var sessions []transcript.Session
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		path := filepath.Join(root, d.Name(), eventsFile)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.ModTime().Before(f.Since) {
			continue
		}
		_, cwd := readStart(path)
		session := transcript.Session{Harness: harness.Copilot, Path: path, Project: cwd, Cwd: cwd}
		if keep(session) {
			sessions = append(sessions, session)
		}
	}
	return sessions, nil
}

// sessionStart is the data of a file's first event.
type sessionStart struct {
	SessionID string `json:"sessionId"`
	Context   struct {
		Cwd string `json:"cwd"`
	} `json:"context"`
}

// readStart returns the session id and launch directory from the file's
// session.start, or empty strings when the first line is not one.
func readStart(path string) (id, cwd string) {
	_ = transcript.EachLine(path, func(raw []byte) bool {
		if e, ok := decode(raw); ok && e.Type == typeSessionStart {
			var s sessionStart
			if json.Unmarshal(e.Data, &s) == nil {
				id, cwd = s.SessionID, s.Context.Cwd
			}
		}
		return false
	})
	return id, cwd
}

// Stream normalizes one session file in file order. A subagent's events sit in
// its root's file under the subagent's agentId, which becomes the ThreadID.
func (a Adapter) Stream(s transcript.Session, f transcript.Filter, emit func(transcript.Event) error) (transcript.Counts, error) {
	st := &stream{filter: f, emit: emit, walks: map[string]*walk{}}
	var emitErr error
	err := transcript.EachLine(s.Path, func(raw []byte) bool {
		st.counts.Bytes += int64(len(raw))
		if len(strings.TrimSpace(string(raw))) == 0 {
			return true
		}
		e, ok := decode(raw)
		if !ok {
			st.counts.Skipped++
			return true
		}
		st.counts.Entries++
		emitErr = st.normalize(e)
		return emitErr == nil
	})
	if err == nil {
		err = emitErr
	}
	return st.counts, err
}

// stream carries one file's session identity, working directory and, per agent,
// the walk state shared with the firing audit. A Stop block's feedback reaches
// the agent that stopped, so each agent remembers its own block.
type stream struct {
	filter transcript.Filter
	emit   func(transcript.Event) error
	counts transcript.Counts
	walks  map[string]*walk

	sessionID string
	cwd       string
}

// normalize reads one decoded event. An event type that carries no evidence, an
// elided payload included, is read and emits nothing.
func (st *stream) normalize(e event) error {
	// Call names and the Stop block reason are remembered before the window
	// applies, so an in-window result or feedback still reads against them.
	w := st.walks[e.AgentID]
	if w == nil {
		w = &walk{}
		st.walks[e.AgentID] = w
	}
	w.note(e)
	switch e.Type {
	case typeSessionStart:
		var s sessionStart
		if json.Unmarshal(e.Data, &s) == nil {
			st.sessionID, st.cwd = s.SessionID, s.Context.Cwd
		}
		return nil
	case typeContextChanged:
		var c struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(e.Data, &c) == nil && c.Cwd != "" {
			st.cwd = c.Cwd
		}
		return nil
	case typeHookEnd:
		if reason, ok := stopBlockReason(e); ok {
			w.feedback = reason
		}
		return nil
	}

	base := transcript.Event{
		SessionID: st.sessionID,
		ThreadID:  e.AgentID,
		Timestamp: e.Timestamp,
		Cwd:       st.cwd,
	}
	switch e.Type {
	case typeUserMessage:
		var m userMessage
		if json.Unmarshal(e.Data, &m) != nil {
			return nil
		}
		// typed runs first so the message consumes a Stop block's reason in any
		// thread. A subagent's prompt comes from its parent agent.
		typed := w.typed(m)
		base.Kind, base.Text = transcript.KindHumanTurn, m.Content
		base.Meta = !typed || e.AgentID != ""
	case typeToolStart:
		// The call is read here rather than from the assistant.message's
		// toolRequests, which list the same calls, so each call emits once.
		var t toolExecution
		if json.Unmarshal(e.Data, &t) != nil {
			return nil
		}
		base.Kind, base.Tool, base.ToolUseID = transcript.KindToolCall, t.ToolName, t.ToolCallID
		base.Shell, base.Target = transcript.IsShellTool(t.ToolName), callTarget(t.Arguments)
	case typeToolComplete:
		var t toolExecution
		if json.Unmarshal(e.Data, &t) != nil {
			return nil
		}
		base.Kind, base.Tool, base.ToolUseID = transcript.KindToolResult, w.names[t.ToolCallID], t.ToolCallID
		base.IsError, base.Text = !t.Success, t.text()
	default:
		return nil
	}
	if !transcript.InWindow(e.Timestamp, st.filter.Since) {
		return nil
	}
	return st.emit(base)
}
