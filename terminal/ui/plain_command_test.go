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

	axon "github.com/atakang7/axon/v2/runtime"
)

func TestPlainRendererStreamSplitAndDeduplication(t *testing.T) {
	var stdout, stderr bytes.Buffer
	p := NewPlain(&stdout, &stderr)
	ctx := context.Background()

	p.Emit(ctx, axon.Event{Kind: axon.KindSessionStart, Session: &axon.SessionInfo{Provider: "openrouter", Model: "demo"}})
	p.Emit(ctx, axon.Event{Kind: axon.KindTurnStart, Turn: 1})
	p.Emit(ctx, axon.Event{Kind: axon.KindUserInput, Text: "hello"})
	p.Emit(ctx, axon.Event{Kind: axon.KindAPICall, Turn: 1})
	p.Emit(ctx, axon.Event{Kind: axon.KindToolCall, Tool: &axon.ToolEvent{ID: "t1", Name: "read_file", Args: json.RawMessage(`{"path":"a.go"}`)}})
	p.Emit(ctx, axon.Event{Kind: axon.KindToolResult, Tool: &axon.ToolEvent{ID: "t1", Name: "read_file", Result: "line1\nline2"}})
	// Failed tool emits ToolError followed by ToolResult; only one footer should be rendered.
	p.Emit(ctx, axon.Event{Kind: axon.KindToolCall, Tool: &axon.ToolEvent{ID: "t2", Name: "bash", Args: json.RawMessage(`{"command":"false"}`)}})
	p.Emit(ctx, axon.Event{Kind: axon.KindToolError, Tool: &axon.ToolEvent{ID: "t2", Name: "bash"}, Err: errors.New("exit 1")})
	p.Emit(ctx, axon.Event{Kind: axon.KindToolResult, Tool: &axon.ToolEvent{ID: "t2", Name: "bash", Result: "exit 1"}})
	p.Emit(ctx, axon.Event{Kind: axon.KindPruneStart, Prune: &axon.PruneInfo{Before: 12000}})
	p.Emit(ctx, axon.Event{Kind: axon.KindPruneEnd, Prune: &axon.PruneInfo{Before: 12000, After: 4000}})
	p.Emit(ctx, axon.Event{Kind: axon.KindToken, Text: "Final answer"})
	p.Emit(ctx, axon.Event{Kind: axon.KindInfo, Text: "note"})
	p.Emit(ctx, axon.Event{Kind: axon.KindError, Err: errors.New("pruner: timeout")})
	p.Emit(ctx, axon.Event{Kind: axon.KindError, Err: errors.New("boom")})
	p.Emit(ctx, axon.Event{Kind: axon.KindTurnEnd, Turn: 1})
	p.Emit(ctx, axon.Event{Kind: axon.KindSessionEnd})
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

type noopModel struct{}

func (noopModel) Complete(ctx context.Context, req axon.Request) (*axon.Msg, error) {
	return &axon.Msg{Role: "assistant", Content: "ok"}, nil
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

	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	sess := axon.NewMemorySession()
	if err := sess.SetCwd(dir); err != nil {
		t.Fatal(err)
	}
	ag, err := axon.New(axon.Config{
		Model:        noopModel{},
		SystemPrompt: "test",
		Session:      sess,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ag.Close()

	// Leading/trailing spaces + aliases.
	if res := runCommand(inHere{ag}, "  /q  "); !res.Quit {
		t.Fatalf("/q should set Quit, got %+v", res)
	}
	if res := runCommand(inHere{ag}, "/?"); !strings.Contains(res.Notice, "/help") || !strings.Contains(res.Notice, "/undo") {
		t.Fatalf("/? should render help text, got %+v", res)
	}
	if res := runCommand(inHere{ag}, "/pwd"); res.Notice != dir {
		t.Fatalf("/pwd = %q, want %q", res.Notice, dir)
	}
	if res := runCommand(inHere{ag}, "/cd"); res.Err == nil {
		t.Fatal("/cd without arg should error")
	}
	if res := runCommand(inHere{ag}, "/cd "+sub); res.Err != nil || !strings.Contains(res.Notice, "sub") {
		t.Fatalf("/cd sub failed: %+v", res)
	}
	if res := runCommand(inHere{ag}, "/session"); res.Err != nil || !strings.Contains(res.Notice, "turn 0") {
		t.Fatalf("/session unexpected: %+v", res)
	}
	if res := runCommand(inHere{ag}, "/undo"); res.Notice != "nothing to undo" {
		t.Fatalf("/undo unexpected: %+v", res)
	}
	if res := runCommand(inHere{ag}, "/new"); !res.Reset || res.Notice != "session cleared" {
		t.Fatalf("/new unexpected: %+v", res)
	}
	if res := runCommand(inHere{ag}, "/model"); !res.SelectModel {
		t.Fatal("/model should set SelectModel")
	}
	if res := runCommand(inHere{ag}, "/pruner"); !res.SelectPruner {
		t.Fatal("/pruner should set SelectPruner")
	}
	if res := runCommand(inHere{ag}, "/explorer"); !res.SelectExplorer {
		t.Fatal("/explorer should set SelectExplorer")
	}
	if res := runCommand(inHere{ag}, "/switch"); !res.SelectSession {
		t.Fatal("/switch should set SelectSession")
	}
	if res := runCommand(inHere{ag}, "/bogus"); res.Err == nil {
		t.Fatal("unknown command should return error")
	}
}

func runCommand(agent Agent, line string) commandResult {
	return runCommandWithControls(agent, nil, line)
}
