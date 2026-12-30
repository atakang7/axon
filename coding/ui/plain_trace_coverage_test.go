package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	axon "github.com/atakang7/axon/v2/runtime"
)

func TestPlainRendersEveryKind(t *testing.T) {
	var out, errOut bytes.Buffer
	p := NewPlain(&out, &errOut)
	ctx := context.Background()

	emit := func(e axon.Event) { p.Emit(ctx, e) }

	// Events missing their payload are ignored.
	for _, k := range []axon.Kind{axon.KindSessionStart, axon.KindToolCall, axon.KindToolResult, axon.KindToolError, axon.KindPruneStart, axon.KindPruneEnd} {
		emit(axon.Event{Kind: k})
	}
	if errOut.Len() != 0 {
		t.Fatalf("payload-less events printed %q", errOut.String())
	}

	emit(axon.Event{Kind: axon.KindSessionStart, Session: &axon.SessionInfo{Provider: "p", Model: "m"}})
	emit(axon.Event{Kind: axon.KindSessionEnd})
	emit(axon.Event{Kind: axon.KindUserInput, Text: "q"})
	emit(axon.Event{Kind: axon.KindTurnStart, Turn: 1})
	emit(axon.Event{Kind: axon.KindTurnEnd, Turn: 1})
	emit(axon.Event{Kind: axon.KindAPICall, Turn: 1})
	emit(axon.Event{Kind: axon.KindToolArgDelta, Tool: &axon.ToolEvent{ArgsDelta: "x"}})
	emit(axon.Event{Kind: axon.KindToken, Text: ""})
	emit(axon.Event{Kind: axon.KindToken, Text: "answer"})
	// A tool without an ID is keyed by name and closed by name.
	emit(axon.Event{Kind: axon.KindToolCall, Tool: &axon.ToolEvent{Name: "read", Args: json.RawMessage(`{"path":"f"}`)}})
	emit(axon.Event{Kind: axon.KindToolResult, Tool: &axon.ToolEvent{Name: "read", Result: "ok"}})
	emit(axon.Event{Kind: axon.KindToolResult, Tool: &axon.ToolEvent{ID: "nope", Name: "nope"}})
	emit(axon.Event{Kind: axon.KindPruneStart, Prune: &axon.PruneInfo{Before: 1200}})
	emit(axon.Event{Kind: axon.KindPruneEnd, Prune: &axon.PruneInfo{Before: 1200, After: 300, Rejected: []string{"b9"}}})
	emit(axon.Event{Kind: axon.KindInfo, Text: "info"})
	emit(axon.Event{Kind: axon.KindError, Err: errors.New("pruner: nope")})
	emit(axon.Event{Kind: axon.KindError, Err: errors.New("bad"), Text: "ctx"})
	emit(axon.Event{Kind: axon.KindError})
	p.Close()
	p.Close() // second close adds nothing

	got := errOut.String()
	for _, want := range []string{"session started · p/m", "session ended", "input · q", "turn 1 started", "turn 1 ended", "calling model", "read", "1.2k tokens", "1.2k → 300", "1 entr(ies) ignored: b9", "info", "pruning failed: nope", "ctx: bad"} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr missing %q:\n%s", want, got)
		}
	}
	if out.String() != "answer\n" {
		t.Errorf("stdout = %q", out.String())
	}
	if cardKey("", "n") != "name:n" || cardKey("i", "n") != "i" {
		t.Error("cardKey")
	}
	p.line("") // empty block prints nothing
}

func TestTraceLogConstructionAndPaths(t *testing.T) {
	if tr, err := NewTraceLog(""); tr != nil || err != nil {
		t.Fatalf("empty path = %v, %v", tr, err)
	}

	// A parent that is a file cannot be created as a directory.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewTraceLog(filepath.Join(blocker, "sub", "t.jsonl")); err == nil {
		t.Error("mkdir under a file must fail")
	}
	// A path that is a directory cannot be opened for writing.
	if _, err := NewTraceLog(t.TempDir()); err == nil {
		t.Error("opening a directory must fail")
	}

	if p := DefaultTracePath(); !strings.Contains(p, filepath.Join("axon", "trace")) || !strings.HasSuffix(p, ".jsonl") {
		t.Errorf("DefaultTracePath = %q", p)
	}
	if runtime.GOOS == "windows" {
		t.Setenv("LocalAppData", "")
	} else {
		t.Setenv("XDG_CACHE_HOME", "")
		t.Setenv("HOME", "")
	}
	if p := DefaultTracePath(); p != "" {
		t.Errorf("DefaultTracePath without a cache dir = %q", p)
	}
}

func TestTraceEmitRecordsEveryPayload(t *testing.T) {
	trace, path := newTestTrace(t)
	if trace.Path() != path {
		t.Fatalf("Path = %q", trace.Path())
	}
	trace.Emit(context.Background(), axon.Event{
		Kind:    axon.KindToolError,
		Time:    time.Now(),
		Err:     errors.New("e"),
		Tool:    &axon.ToolEvent{ID: "1", Name: "n"},
		Prune:   &axon.PruneInfo{Before: 2, After: 1},
		Session: &axon.SessionInfo{ID: "s"},
	})
	trace.Close()
	lines := readTrace(t, path)
	if len(lines) != 1 {
		t.Fatalf("lines = %d", len(lines))
	}
	for _, key := range []string{"err", "tool", "prune", "session"} {
		if _, ok := lines[0][key]; !ok {
			t.Errorf("trace line missing %q: %v", key, lines[0])
		}
	}
}

func TestRemainingClosures(t *testing.T) {
	// Run's production wrapper: a cancelled context ends it at once.
	agent, _ := newTestAgent(t, &scriptedModel{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var b Bridge
	extraProgramOptions = []tea.ProgramOption{tea.WithInput(nil), tea.WithOutput(&bytes.Buffer{})}
	defer func() { extraProgramOptions = nil }()
	if err := Run(ctx, &b, Options{Agent: agent, Context: ctx}); err == nil {
		t.Error("Run with a cancelled context must return an error")
	}

	// The prompt function draws a glyph on the first line and padding after.
	m := newTestModel(t)
	m.input.SetValue("one\ntwo")
	if v := m.input.View(); !strings.Contains(v, glyphPrompt) {
		t.Errorf("input view = %q", v)
	}

	// A window resize outside the picker resizes the model.
	m, _ = step(t, m, tea.WindowSizeMsg{Width: 50})
	if m.width != 50 {
		t.Errorf("width = %d", m.width)
	}

	// The elapsed tick fires its message.
	if _, ok := tickElapsed()().(elapsedTickMsg); !ok {
		t.Error("tickElapsed must produce elapsedTickMsg")
	}

	// A card with only whitespace output reports ok.
	if f := (toolCard{Result: "\n\n"}).footer(); !strings.Contains(f, "ok") {
		t.Errorf("footer = %q", f)
	}
}

func TestUndoAndCdCommands(t *testing.T) {
	agent, dir := newTestAgent(t, &scriptedModel{}, nil)
	if res := runCommand(agent, "/undo"); res.Notice != "nothing to undo" {
		t.Errorf("/undo = %+v", res)
	}
	if res := runCommand(agent, "/cd"); res.Err == nil {
		t.Error("/cd without a path must fail")
	}
	if res := runCommand(agent, "/cd "+filepath.Join(dir, "missing")); res.Err == nil {
		t.Error("/cd to a missing dir must fail")
	}
	sub := filepath.Join(dir, "sub")
	_ = os.Mkdir(sub, 0o700)
	if res := runCommand(agent, "/cd "+sub); !strings.HasPrefix(res.Notice, "cwd ") {
		t.Errorf("/cd = %+v", res)
	}

	// /undo after a recorded edit reverts it.
	target := filepath.Join(dir, "a.txt")
	_ = os.WriteFile(target, []byte("after"), 0o600)
	agent.Session().RecordEdit(target, "before")
	agent2 := agent
	if res := runCommand(agent2, "/undo"); !strings.HasPrefix(res.Notice, "reverted ") {
		t.Errorf("/undo after write = %+v", res)
	}
	if b, _ := os.ReadFile(target); string(b) != "before" {
		t.Errorf("undo left %q", b)
	}
}
