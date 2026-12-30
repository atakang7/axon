package axon

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// Each new_chat brother call is its own job: it runs now and in parallel, and
// returns its own answer, never the first call's, and is not capped by the
// coding budget.
func TestNewChatBrotherCallsEachGetTheirOwnAnswer(t *testing.T) {
	h := newToolHarness(t)
	var mu sync.Mutex
	running, most := 0, 0
	h.a.tools = []Tool{{Name: "brother", Schema: map[string]any{"type": "object"}, Fn: func(_ context.Context, in json.RawMessage) (string, error) {
		mu.Lock()
		running++
		if running > most {
			most = running
		}
		mu.Unlock()
		time.Sleep(40 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		var a struct{ Prompt string }
		_ = json.Unmarshal(in, &a)
		return "answer to " + a.Prompt, nil
	}}}
	const n = 12 // over the budget of 10
	calls := make([]ToolCall, n)
	for i := range calls {
		calls[i] = ToolCall{ID: "c" + string(rune('a'+i)), Type: "function"}
		calls[i].Function.Name = "brother"
		calls[i].Function.Arguments = `{"prompt":"session ` + string(rune('a'+i)) + `","new_chat":true}`
	}
	h.a.session.Append(Msg{Role: "assistant", ToolCalls: calls})
	out := make([]Msg, n)
	var wg sync.WaitGroup
	for i := range calls {
		wg.Add(1)
		go func(i int) { defer wg.Done(); out[i], _ = h.a.execTool(context.Background(), calls[i]) }(i)
	}
	wg.Wait()
	for i, m := range out {
		want := "answer to session " + string(rune('a'+i))
		if !strings.HasPrefix(m.Content, want) || m.ToolFailed {
			t.Fatalf("call %d got %q, want its own answer %q", i, m.Content, want)
		}
	}
	if most < 2 {
		t.Fatalf("new_chat calls ran one at a time (max %d at once)", most)
	}
}

func TestNewChatCall(t *testing.T) {
	for in, want := range map[string]bool{`{"new_chat":true}`: true, `{"new_chat":false}`: false, `{}`: false, `x`: false} {
		if newChatCall(json.RawMessage(in)) != want {
			t.Fatalf("newChatCall(%s) != %v", in, want)
		}
	}
}
