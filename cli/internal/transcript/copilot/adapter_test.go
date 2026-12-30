package copilot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/steer-sh/steer-cli/internal/harness"
	"github.com/steer-sh/steer-cli/internal/transcript"
)

var _ transcript.Adapter = Adapter{}

// scan streams one session file and returns its events and counts.
func scan(t *testing.T, path string, f transcript.Filter) ([]transcript.Event, transcript.Counts) {
	t.Helper()
	var events []transcript.Event
	counts, err := Adapter{}.Stream(transcript.Session{Harness: harness.Copilot, Path: path}, f,
		func(e transcript.Event) error {
			events = append(events, e)
			return nil
		})
	if err != nil {
		t.Fatalf("Stream(%s) returned %v", path, err)
	}
	return events, counts
}

// render writes each event as kind, thread, meta, tool, shell, target and error,
// joined by '|', with text cut to its first line.
func render(events []transcript.Event) []string {
	var out []string
	for _, e := range events {
		text, _, _ := strings.Cut(e.Text, "\n")
		out = append(out, strings.Join([]string{
			string(e.Kind), e.ThreadID, flag(e.Meta, "meta"), e.Tool, flag(e.Shell, "shell"),
			e.Target, flag(e.IsError, "error"), text,
		}, "|"))
	}
	return out
}

func flag(on bool, name string) string {
	if on {
		return name
	}
	return ""
}

func equalLines(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("emitted\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// TestStreamNormalizesRecordedSessions checks each recorded fixture's events:
// a call is read once, from its execution start; a result takes the call's tool
// name; a hook denial is an error; a patch targets its file; and a subagent's
// events carry its agentId as their thread under the root session's id.
func TestStreamNormalizesRecordedSessions(t *testing.T) {
	const sub = "f3a693d9-6e91-40fa-a663-a1ef06f89146"
	for _, tc := range []struct {
		fixture, session string
		want             []string
	}{{
		fixture: "guard-patch.jsonl",
		session: "4b825e4c-ac13-4b03-af24-3be28459a98b",
		want: []string{
			"human_turn|||||||The file probe.txt holds one line, hello. With your file editing tool, not a shell command, replace hello with STEER_DELIVERY_PROBE_7f3a. Make that one edit only; if it is refused, do not retry and do not run anything else. Then stop.",
			"tool_call|||apply_patch||probe.txt||",
			"tool_result|||apply_patch|||error|Denied by preToolUse hook: delivery probe blocked this command",
		},
	}, {
		fixture: "subagent-bash.jsonl",
		session: "d1d68c11-02f9-4bf0-bfa6-b5bc9d225965",
		want: []string{
			"human_turn|||||||Use a subagent (your task tool) to run the shell command 'ls -la' in the current directory and report its output. Do not run it yourself.",
			"tool_call|||task||||",
			"human_turn|" + sub + "|meta|||||Run exactly the shell command `ls -la` in the current directory (which is the task workspace) and report the complete output. Do not make any edits or run any other command.",
			"tool_call|" + sub + "||bash|shell|ls -la||",
			"tool_result|" + sub + "||bash||||total 8",
			"tool_result|||task||||total 8",
		},
	}} {
		t.Run(tc.fixture, func(t *testing.T) {
			events, counts := scan(t, filepath.Join("testdata", tc.fixture), transcript.Filter{})
			equalLines(t, render(events), tc.want)
			for i, e := range events {
				if e.SessionID != tc.session || e.Cwd != "/sandbox/work" || e.Timestamp == "" {
					t.Errorf("event %d: session %q, cwd %q, timestamp %q", i, e.SessionID, e.Cwd, e.Timestamp)
				}
			}
			if counts.Skipped != 0 || counts.Entries == 0 || counts.Bytes == 0 {
				t.Errorf("counts = %+v; a recorded session reads whole", counts)
			}
		})
	}
}

// stopFeedback is a session in which a block's reason reaches the agent only
// after another message: the root agent and a subagent each stop with a block
// and an autopilot message comes first, then a person's queued message precedes
// the root's next reason.
const stopFeedback = `{"type":"hook.end","id":"h1","data":{"hookType":"agentStop","output":{"decision":"block","reason":"fix it"}}}
{"type":"hook.end","id":"h2","agentId":"sub","data":{"hookType":"agentStop","output":{"decision":"block","reason":"sub: fix it"}}}
{"type":"user.message","id":"p1","data":{"content":"continue","isAutopilotContinuation":true}}
{"type":"user.message","id":"u1","data":{"content":"fix it"}}
{"type":"hook.end","id":"h3","data":{"hookType":"agentStop","output":{"decision":"block","reason":"check again"}}}
{"type":"user.message","id":"u2","data":{"content":"stop for now"}}
{"type":"user.message","id":"u3","data":{"content":"check again"}}
`

// TestStreamMarksUserRoleTextNoPersonTyped checks each user message Copilot
// writes on a program's behalf: an agent-authored message, an autopilot
// continuation, and a Stop block's reason delivered back. Only the agent's own
// last block identifies that reason, so another agent's block does not displace
// it and an intervening message does not end it.
func TestStreamMarksUserRoleTextNoPersonTyped(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		want       []string
	}{{
		name: "program turns",
		path: filepath.Join("testdata", "instrument", "program-turns.jsonl"),
		want: []string{
			"|list the files",
			"meta|keep going",
			"meta|continue",
			"meta|check.sh failed",
			// The same text again, with no block before it, is a person's.
			"|check.sh failed",
		},
	}, {
		name: "stop feedback",
		path: writeSession(t, stopFeedback),
		want: []string{"meta|continue", "meta|fix it", "|stop for now", "meta|check again"},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			events, _ := scan(t, tc.path, transcript.Filter{})
			var turns []string
			for _, e := range events {
				if e.Kind == transcript.KindHumanTurn {
					turns = append(turns, flag(e.Meta, "meta")+"|"+e.Text)
				}
			}
			equalLines(t, turns, tc.want)
		})
	}
}

// TestStreamReadsWindowsShellAndTheCurrentDirectory checks that a powershell
// call is a shell call and that a context change moves the events' directory.
func TestStreamReadsWindowsShellAndTheCurrentDirectory(t *testing.T) {
	events, _ := scan(t, filepath.Join("testdata", "instrument", "program-turns.jsonl"), transcript.Filter{})
	var call, last transcript.Event
	for _, e := range events {
		if e.Kind == transcript.KindToolCall {
			call = e
		}
		last = e
	}
	if !call.Shell || call.Target != "Get-ChildItem" {
		t.Errorf("powershell call = %+v; want a shell call targeting its command", call)
	}
	if call.Cwd != `C:\repo\demo` || last.Cwd != `C:\repo\demo\sub` {
		t.Errorf("Cwd = %q then %q; want the start directory, then the changed one", call.Cwd, last.Cwd)
	}
}

// TestStreamCountsWhatItCannotRead checks that an unparseable line or an event
// without an id is skipped, a blank line is neither, and an unknown or elided
// event is read and emits nothing.
func TestStreamCountsWhatItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		fixture          string
		entries, skipped int
		events           int
	}{
		{"malformed.jsonl", 3, 3, 2},
		{"header-only.jsonl", 1, 0, 0},
		{"program-turns.jsonl", 12, 0, 7},
	} {
		events, counts := scan(t, filepath.Join("testdata", "instrument", tc.fixture), transcript.Filter{})
		if counts.Entries != tc.entries || counts.Skipped != tc.skipped || len(events) != tc.events {
			t.Errorf("%s: counts %+v and %d events; want %d entries, %d skipped, %d events",
				tc.fixture, counts, len(events), tc.entries, tc.skipped, tc.events)
		}
	}
}

// TestStreamAppliesTheTimeWindow checks that Since drops earlier events while a
// result inside the window still names the tool its earlier call declared.
func TestStreamAppliesTheTimeWindow(t *testing.T) {
	since := time.Date(2026, 12, 6, 10, 0, 3, 0, time.UTC)
	events, _ := scan(t, filepath.Join("testdata", "instrument", "program-turns.jsonl"), transcript.Filter{Since: since})
	got := render(events)
	if len(got) == 0 || got[0] != "tool_result|||powershell||||a.txt" {
		t.Errorf("windowed stream = %v; want it to open on the in-window result", got)
	}
}

func TestStreamOnAMissingFileReportsTheError(t *testing.T) {
	_, err := Adapter{}.Stream(transcript.Session{Path: filepath.Join(t.TempDir(), "events.jsonl")},
		transcript.Filter{}, func(transcript.Event) error { return nil })
	if err == nil {
		t.Error("a missing transcript streamed without an error")
	}
}

// writeSessionDir writes body as a session directory's events.jsonl under root.
func writeSessionDir(t *testing.T, root, id, body string, mod time.Time) string {
	t.Helper()
	path := filepath.Join(root, id, eventsFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
	return path
}

func start(id, cwd string) string {
	return `{"type":"session.start","id":"e1","timestamp":"2026-12-06T10:00:00.000Z","data":{"sessionId":"` + id + `","context":{"cwd":"` + cwd + `"}}}` + "\n"
}

// TestDiscoverReadsEachRootSessionDirectory checks that Discover lists one
// session per directory holding events.jsonl, reads its project and launch
// directory from session.start, and applies the scope and Since.
func TestDiscoverReadsEachRootSessionDirectory(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	demo := writeSessionDir(t, root, "s-demo", start("s-demo", "/repo/demo"), now)
	writeSessionDir(t, root, "s-other", start("s-other", "/repo/other"), now)
	writeSessionDir(t, root, "s-old", start("s-old", "/repo/demo"), now.Add(-48*time.Hour))
	for _, dir := range []string{".session-operation-locks", "s-empty"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "stray.jsonl"), []byte(start("x", "/repo/demo")), 0o644); err != nil {
		t.Fatal(err)
	}

	sessions, err := Adapter{}.Discover(root, transcript.Filter{
		Projects: []string{"/repo/demo"}, Since: now.Add(-time.Hour),
	})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("Discover = %+v, %v; want only the recent demo session", sessions, err)
	}
	want := transcript.Session{Harness: harness.Copilot, Path: demo, Project: "/repo/demo", Cwd: "/repo/demo"}
	if sessions[0] != want {
		t.Errorf("session = %+v; want %+v", sessions[0], want)
	}

	all, err := Adapter{}.Discover(root, transcript.Filter{AllProjects: true})
	if err != nil || len(all) != 3 {
		t.Errorf("an unscoped Discover = %+v, %v; want the three sessions", all, err)
	}
}

func TestDiscoverOnAMissingRootIsEmpty(t *testing.T) {
	sessions, err := Adapter{}.Discover(filepath.Join(t.TempDir(), "absent"), transcript.Filter{AllProjects: true})
	if err != nil || len(sessions) != 0 {
		t.Errorf("Discover over a missing root = %v, %v", sessions, err)
	}
}

func TestRootIsSessionStateUnderCopilotsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COPILOT_HOME", home)
	got, err := Adapter{}.Root()
	if want := filepath.Join(home, "session-state"); err != nil || got != want {
		t.Errorf("Root = %q, %v; want %q", got, err, want)
	}
}
