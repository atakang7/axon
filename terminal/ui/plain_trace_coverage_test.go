package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/atakang7/axon/v2/acp/view"
)

func TestPlainRendersEveryKind(t *testing.T) {
	var out, errOut bytes.Buffer
	p := NewPlain(&out, &errOut)
	ctx := context.Background()

	emit := func(e view.Event) { p.Emit(ctx, e) }

	// Events missing their payload are ignored.
	for _, k := range []view.Kind{view.KindSessionStart, view.KindToolCall, view.KindToolResult, view.KindToolError, view.KindPruneStart, view.KindPruneEnd} {
		emit(view.Event{Kind: k})
	}
	if errOut.Len() != 0 {
		t.Fatalf("payload-less events printed %q", errOut.String())
	}

	emit(view.Event{Kind: view.KindSessionStart, Session: &view.SessionInfo{Provider: "p", Model: "m"}})
	emit(view.Event{Kind: view.KindSessionEnd})
	emit(view.Event{Kind: view.KindUserInput, Text: "q"})
	emit(view.Event{Kind: view.KindTurnStart, Turn: 1})
	emit(view.Event{Kind: view.KindTurnEnd, Turn: 1})
	emit(view.Event{Kind: view.KindAPICall, Turn: 1})
	emit(view.Event{Kind: view.KindToolArgDelta, Tool: &view.ToolEvent{ArgsDelta: "x"}})
	emit(view.Event{Kind: view.KindToken, Text: ""})
	emit(view.Event{Kind: view.KindToken, Text: "answer"})
	// A tool without an ID is keyed by name and closed by name.
	emit(view.Event{Kind: view.KindToolCall, Tool: &view.ToolEvent{Name: "read", Args: json.RawMessage(`{"path":"f"}`)}})
	emit(view.Event{Kind: view.KindToolResult, Tool: &view.ToolEvent{Name: "read", Result: "ok"}})
	emit(view.Event{Kind: view.KindToolResult, Tool: &view.ToolEvent{ID: "nope", Name: "nope"}})
	emit(view.Event{Kind: view.KindPruneStart, Prune: &view.PruneInfo{Before: 1200}})
	emit(view.Event{Kind: view.KindPruneEnd, Prune: &view.PruneInfo{Before: 1200, After: 300, Rejected: []string{"b9"}}})
	emit(view.Event{Kind: view.KindInfo, Text: "info"})
	emit(view.Event{Kind: view.KindError, Err: errors.New("pruner: nope")})
	emit(view.Event{Kind: view.KindError, Err: errors.New("bad"), Text: "ctx"})
	emit(view.Event{Kind: view.KindError})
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
	agent := newFake()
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
	agent := newFake()
	if res := runCommand(agent, "/undo"); res.Notice != "nothing to undo" {
		t.Errorf("/undo = %+v", res)
	}
	if res := runCommand(agent, "/cd missing"); res.Err == nil {
		t.Error("/cd to a missing dir must fail")
	}
	if res := runCommand(agent, "/cd sub"); res.Notice != "cwd sub" {
		t.Errorf("/cd = %+v", res)
	}
	agent.edited = "a.txt"
	if res := runCommand(agent, "/undo"); res.Notice != "reverted a.txt" {
		t.Errorf("/undo after write = %+v", res)
	}
}
