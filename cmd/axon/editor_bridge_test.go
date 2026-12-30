package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	axon "github.com/atakang7/axon/v2/runtime"
)

// A step's images reach the agent as absolute paths and its files are listed
// after the prompt; an unreadable attachment fails the step instead of being
// dropped.
func TestStepInputAttachments(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "a.png")
	doc := filepath.Join(dir, "notes.txt")
	for _, p := range []string{img, doc} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text, images, err := stepInput(editorRequest{Text: "look", Images: []string{img}, Files: []string{doc}})
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 || images[0] != img {
		t.Fatalf("images = %v", images)
	}
	if !strings.HasPrefix(text, "look\n\nAttached files:\n- ") || !strings.Contains(text, doc) {
		t.Fatalf("text = %q", text)
	}
	if _, _, err := stepInput(editorRequest{Text: "x", Images: []string{filepath.Join(dir, "gone.png")}}); err == nil {
		t.Fatal("a missing image was accepted")
	}
	if _, _, err := stepInput(editorRequest{Text: "x", Files: []string{filepath.Join(dir, "gone.txt")}}); err == nil {
		t.Fatal("a missing file was accepted")
	}
}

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
