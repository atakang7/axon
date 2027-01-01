package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func TestRemainingClosures(t *testing.T) {
	// Run's production wrapper: a cancelled context ends it at once.
	agent, _ := newTestAgent(t, &scriptedModel{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var b Bridge
	extraProgramOptions = []tea.ProgramOption{tea.WithInput(nil), tea.WithOutput(&bytes.Buffer{})}
	defer func() { extraProgramOptions = nil }()
	if err := Run(ctx, &b, Options{Agent: inHere{agent}, Context: ctx}); err == nil {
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
	if res := runCommand(inHere{agent}, "/undo"); res.Notice != "nothing to undo" {
		t.Errorf("/undo = %+v", res)
	}
	if res := runCommand(inHere{agent}, "/cd"); res.Err == nil {
		t.Error("/cd without a path must fail")
	}
	if res := runCommand(inHere{agent}, "/cd "+filepath.Join(dir, "missing")); res.Err == nil {
		t.Error("/cd to a missing dir must fail")
	}
	sub := filepath.Join(dir, "sub")
	_ = os.Mkdir(sub, 0o700)
	if res := runCommand(inHere{agent}, "/cd "+sub); !strings.HasPrefix(res.Notice, "cwd ") {
		t.Errorf("/cd = %+v", res)
	}

	// /undo after a recorded edit reverts it.
	target := filepath.Join(dir, "a.txt")
	_ = os.WriteFile(target, []byte("after"), 0o600)
	agent.Session().RecordEdit(target, "before")
	agent2 := agent
	if res := runCommand(inHere{agent2}, "/undo"); !strings.HasPrefix(res.Notice, "reverted ") {
		t.Errorf("/undo after write = %+v", res)
	}
	if b, _ := os.ReadFile(target); string(b) != "before" {
		t.Errorf("undo left %q", b)
	}
}
