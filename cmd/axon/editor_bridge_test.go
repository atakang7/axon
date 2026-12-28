package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2"
)

// history carries the conversation, attachments and plan, not the system
// prompt, and cuts long tool results.
func TestHistoryOf(t *testing.T) {
	s := axon.LoadOrCreateSessionAt(filepath.Join(t.TempDir(), "s.json"))
	s.Messages = []axon.Msg{
		{Role: "system", Content: "you are an agent"},
		{Role: "user", Content: "hi", Images: []string{"/x.png"}},
		{Role: "tool", Content: strings.Repeat("a", historyResultLimit+10), ToolCallID: "c1"},
		{Role: "system", Content: "[the edit to /f was reverted; the file is back to its previous contents]"},
	}
	s.Todos = []axon.Todo{{Content: "step", Status: "in_progress"}}
	h := historyOf(s)
	msgs := h["messages"].([]axon.Msg)
	if len(msgs) != 3 || msgs[0].Role != "user" || msgs[0].Images[0] != "/x.png" {
		t.Fatalf("messages = %+v", msgs)
	}
	if len(msgs[1].Content) > historyResultLimit+10 {
		t.Fatal("a long tool result was not cut")
	}
	if len(s.Messages[2].Content) != historyResultLimit+10 {
		t.Fatal("history changed the session's own log")
	}
	if todos := h["todos"].([]axon.Todo); len(todos) != 1 || todos[0].Status != "in_progress" {
		t.Fatalf("todos = %+v", todos)
	}
}
