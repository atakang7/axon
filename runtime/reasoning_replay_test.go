package axon

import (
	"context"
	"encoding/json"
	"testing"
)

// The current turn's reasoning goes back to the model; earlier turns' does not.
func TestWireMessagesReplaysCurrentTurnReasoning(t *testing.T) {
	msgs := []Msg{
		{Role: "user", Content: "a"},
		{Role: "assistant", Reasoning: "old"},
		{Role: "user", Content: "b"},
		{Role: "assistant", Reasoning: "plan"},
		{Role: "tool", Content: "ok"},
		{Role: "assistant", Reasoning: "next"},
	}
	out := wireMessages(msgs)
	if out[1].Reasoning != "" {
		t.Fatalf("earlier turn reasoning sent: %q", out[1].Reasoning)
	}
	if out[3].Reasoning != "plan" || out[5].Reasoning != "next" {
		t.Fatalf("current turn reasoning dropped: %+v", out)
	}
	if msgs[1].Reasoning != "old" {
		t.Fatal("history was mutated")
	}
}

// A mid-turn runtime note after a tool result must not create a synthetic user
// message that makes wireMessages strip the current turn's reasoning_content.
func TestWithTurnNotePreservesCurrentTurnReasoning(t *testing.T) {
	msgs := []Msg{
		{Role: "user", Content: "solve"},
		{Role: "assistant", Reasoning: "deep derivation"},
		{Role: "tool", Content: "ok"},
	}
	out := wireMessages(withTurnNote(msgs, "[what did this just prove, and what's the sharpest next move?]"))
	if len(out) != 3 {
		t.Fatalf("len(out) = %d, want 3 (appended to tool message)", len(out))
	}
	if out[1].Reasoning != "deep derivation" {
		t.Fatalf("current turn reasoning was stripped: %q", out[1].Reasoning)
	}
	if out[2].Role != "tool" || msgs[2].Content != "ok" {
		t.Fatalf("tool message wrong or history mutated: out=%+v orig=%+v", out[2], msgs[2])
	}
}

func TestRequestBodyEncodesDirectReasoningContent(t *testing.T) {
	c, err := NewClient(ClientConfig{
		Provider: Provider{BaseURL: "https://api.example.com/v1", Model: "reasoner"},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	raw, err := c.requestBody(context.Background(), Request{
		Messages: []Msg{
			{Role: "user", Content: "solve"},
			{Role: "assistant", Reasoning: "my plan"},
			{Role: "tool", ToolCallID: "1", Content: "ok"},
		},
	})
	if err != nil {
		t.Fatalf("requestBody: %v", err)
	}
	var body struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body.Messages[1]["reasoning_content"] != "my plan" {
		t.Fatalf("expected reasoning_content on direct provider, got %+v", body.Messages[1])
	}
}

func TestSessionContextMessagesPreservesReasoningInRequest(t *testing.T) {
	s := &Session{
		Messages: []Msg{
			{Role: "user", Content: "solve"},
			{Role: "assistant", Reasoning: "interleaved plan", ToolCalls: []ToolCall{{ID: "c1", Type: "function"}}},
			{Role: "tool", ToolCallID: "c1", ToolName: "bash", Content: "ok"},
		},
	}

	c, err := NewClient(ClientConfig{
		Provider: Provider{BaseURL: "https://api.example.com/v1", Model: "reasoner"},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	raw, err := c.requestBody(context.Background(), Request{Messages: s.ContextMessages(0)})
	if err != nil {
		t.Fatalf("requestBody: %v", err)
	}
	var body struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body.Messages[1]["reasoning_content"] != "interleaved plan" {
		t.Fatalf("expected reasoning_content from Session.ContextMessages, got %+v", body.Messages[1])
	}
}
