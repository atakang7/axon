package brain

import (
	"context"
	"testing"
)

// BenchmarkTurn is what the loop itself adds to a spoken turn: the model
// answers at once, calls one tool and then speaks.
func BenchmarkTurn(b *testing.B) {
	model := &scriptedStreamModel{fn: func(msgs []ChatMessage, say func(string)) ChatMessage {
		if msgs[len(msgs)-1].Role == "tool" {
			say("It is saved now.")
			return ChatMessage{Role: "assistant", Content: "It is saved now."}
		}
		call := ToolCall{ID: "1", Type: "function"}
		call.Function.Name, call.Function.Arguments = "recall_memory", `{"query":"tv"}`
		return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{call}}
	}}
	brain := &Brain{Model: model}
	for b.Loop() {
		res, err := brain.HandleStream(context.Background(), "what about the tv", func(string) {}, nil)
		if err != nil || res.Spoken != "It is saved now." || len(res.ToolsUsed) != 1 {
			b.Fatalf("%+v, %v", res, err)
		}
	}
}

type scriptedStreamModel struct {
	fn func(msgs []ChatMessage, onDelta func(string)) ChatMessage
}

func (m *scriptedStreamModel) StreamComplete(_ context.Context, msgs []ChatMessage, _ []ToolSpec, onDelta func(string)) (ChatMessage, error) {
	return m.fn(msgs, onDelta), nil
}
