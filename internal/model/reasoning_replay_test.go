package model

import "testing"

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
