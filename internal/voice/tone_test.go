package voice

import (
	"testing"
	"time"
)

// Warmth lasts while the talk is warm. A task ends it, even one she laughs at.
func TestATaskEndsTheMood(t *testing.T) {
	look := ToolCall{ID: "1", Type: "function"}
	look.Function.Name, look.Function.Arguments = "recall_memory", `{"query":"x"}`
	for name, c := range map[string]struct {
		says  string
		tool  bool
		depth int
	}{
		"still laughing":     {"[laughs] He really said that?", false, 4},
		"a plain answer":     {"It's four o'clock.", false, 2},
		"a task with a joke": {"[chuckles] Volume is down.", true, 2},
	} {
		t.Run(name, func(t *testing.T) {
			mem := memoryIn(t.TempDir())
			mem.UpdateMood(time.Now(), "playful", "high", 3)
			called := !c.tool
			b := &Brain{Memory: mem, Model: &scriptedStreamModel{fn: func(_ []ChatMessage, say func(string)) ChatMessage {
				if !called {
					called = true
					return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{look}}
				}
				say(c.says)
				return ChatMessage{Role: "assistant", Content: c.says}
			}}}
			if _, err := b.HandleStream(t.Context(), "hey", func(string) {}, nil); err != nil {
				t.Fatal(err)
			}
			if _, _, depth := mem.EffectiveMood(time.Now()); depth != c.depth {
				t.Errorf("depth %d, want %d", depth, c.depth)
			}
		})
	}
}
