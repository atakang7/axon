package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/acp/view"
)

func TestPlainRendererStreamSplitAndDeduplication(t *testing.T) {
	var stdout, stderr bytes.Buffer
	p := NewPlain(&stdout, &stderr)
	ctx := context.Background()

	p.Emit(ctx, view.Event{Kind: view.KindSessionStart, Session: &view.SessionInfo{Provider: "openrouter", Model: "demo"}})
	p.Emit(ctx, view.Event{Kind: view.KindTurnStart, Turn: 1})
	p.Emit(ctx, view.Event{Kind: view.KindUserInput, Text: "hello"})
	p.Emit(ctx, view.Event{Kind: view.KindAPICall, Turn: 1})
	p.Emit(ctx, view.Event{Kind: view.KindToolCall, Tool: &view.ToolEvent{ID: "t1", Name: "read_file", Args: json.RawMessage(`{"path":"a.go"}`)}})
	p.Emit(ctx, view.Event{Kind: view.KindToolResult, Tool: &view.ToolEvent{ID: "t1", Name: "read_file", Result: "line1\nline2"}})
	// Failed tool emits ToolError followed by ToolResult; only one footer should be rendered.
	p.Emit(ctx, view.Event{Kind: view.KindToolCall, Tool: &view.ToolEvent{ID: "t2", Name: "bash", Args: json.RawMessage(`{"command":"false"}`)}})
	p.Emit(ctx, view.Event{Kind: view.KindToolError, Tool: &view.ToolEvent{ID: "t2", Name: "bash"}, Err: errors.New("exit 1")})
	p.Emit(ctx, view.Event{Kind: view.KindToolResult, Tool: &view.ToolEvent{ID: "t2", Name: "bash", Result: "exit 1"}})
	p.Emit(ctx, view.Event{Kind: view.KindPruneStart, Prune: &view.PruneInfo{Before: 12000}})
	p.Emit(ctx, view.Event{Kind: view.KindPruneEnd, Prune: &view.PruneInfo{Before: 12000, After: 4000}})
	p.Emit(ctx, view.Event{Kind: view.KindToken, Text: "Final answer"})
	p.Emit(ctx, view.Event{Kind: view.KindInfo, Text: "note"})
	p.Emit(ctx, view.Event{Kind: view.KindError, Err: errors.New("pruner: timeout")})
	p.Emit(ctx, view.Event{Kind: view.KindError, Err: errors.New("boom")})
	p.Emit(ctx, view.Event{Kind: view.KindTurnEnd, Turn: 1})
	p.Emit(ctx, view.Event{Kind: view.KindSessionEnd})
	p.Close()

	// Answer tokens go exclusively to stdout; notices/cards/errors go to stderr.
	if stdout.String() != "Final answer\n" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "Final answer\n")
	}
	errOut := stderr.String()
	for _, want := range []string{"openrouter/demo", "read_file", "a.go", "exit 1", "pruning failed: timeout", "boom", "session ended"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr missing %q:\n%s", want, errOut)
		}
	}
	// Ensure duplicate footer wasn't printed for t2.
	if strings.Count(errOut, "exit 1") != 1 {
		t.Fatalf("expected failed tool error once, got %d in:\n%s", strings.Count(errOut, "exit 1"), errOut)
	}
}

func TestSlashCommandsAndAliases(t *testing.T) {
	if isCommand("/") || isCommand("//comment") || isCommand("hello") {
		t.Fatal("non-commands should not match isCommand")
	}
	if !isCommand("/help") || !isCommand("/q") {
		t.Fatal("valid commands should match isCommand")
	}

	// Nil agent safety on /pwd and /session.
	if res := runCommand(nil, "/pwd"); res.Err == nil {
		t.Fatal("expected error for /pwd with nil agent")
	}
	if res := runCommand(nil, "/session"); res.Err == nil {
		t.Fatal("expected error for /session with nil agent")
	}

	ag := newFake()
	dir, sub := ag.state.Session.Cwd, "/work/shop/sub"

	// Leading/trailing spaces + aliases.
	if res := runCommand(ag, "  /q  "); !res.Quit {
		t.Fatalf("/q should set Quit, got %+v", res)
	}
	if res := runCommand(ag, "/?"); !strings.Contains(res.Notice, "/help") || !strings.Contains(res.Notice, "/undo") {
		t.Fatalf("/? should render help text, got %+v", res)
	}
	if res := runCommand(ag, "/pwd"); res.Notice != dir {
		t.Fatalf("/pwd = %q, want %q", res.Notice, dir)
	}
	if res := runCommand(ag, "/cd"); res.Err == nil {
		t.Fatal("/cd without arg should error")
	}
	if res := runCommand(ag, "/cd "+sub); res.Err != nil || !strings.Contains(res.Notice, "sub") {
		t.Fatalf("/cd sub failed: %+v", res)
	}
	if res := runCommand(ag, "/session"); res.Err != nil || !strings.Contains(res.Notice, "turn 0") {
		t.Fatalf("/session unexpected: %+v", res)
	}
	if res := runCommand(ag, "/undo"); res.Notice != "nothing to undo" {
		t.Fatalf("/undo unexpected: %+v", res)
	}
	if res := runCommand(ag, "/new"); !res.Reset || res.Notice != "session cleared" {
		t.Fatalf("/new unexpected: %+v", res)
	}
	if res := runCommand(ag, "/model"); !res.SelectModel {
		t.Fatal("/model should set SelectModel")
	}
	if res := runCommand(ag, "/pruner"); !res.SelectPruner {
		t.Fatal("/pruner should set SelectPruner")
	}
	if res := runCommand(ag, "/explorer"); !res.SelectExplorer {
		t.Fatal("/explorer should set SelectExplorer")
	}
	if res := runCommand(ag, "/switch"); !res.SelectSession {
		t.Fatal("/switch should set SelectSession")
	}
	if res := runCommand(ag, "/bogus"); res.Err == nil {
		t.Fatal("unknown command should return error")
	}
}

func runCommand(agent Agent, line string) commandResult {
	return runCommandWithControls(agent, nil, line)
}
