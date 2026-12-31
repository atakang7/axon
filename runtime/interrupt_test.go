package axon

import (
	"context"
	"encoding/json"
	"testing"
)

// A provider refuses a request in which a tool call has no answer, so an
// interrupted batch must not reach it that way.
func TestAnInterruptedBatchCanBeContinued(t *testing.T) {
	cfg := noToolsConfig(t)
	var a *Agent
	cfg.Tools = []Tool{
		fnTool("first", func(context.Context, json.RawMessage) (string, error) { a.Interrupt(); return "first ran", nil }),
		fnTool("second", func(context.Context, json.RawMessage) (string, error) { return "x", nil }),
	}
	batch := &Msg{Role: "assistant", ToolCalls: make([]ToolCall, 2)}
	for i, name := range []string{"first", "second"} {
		batch.ToolCalls[i].ID, batch.ToolCalls[i].Function.Name, batch.ToolCalls[i].Function.Arguments = name, name, "{}"
	}
	q := newQueueModel(scriptedReply{msg: batch}, scriptedReply{msg: &Msg{Role: "assistant", Content: "ok"}})
	cfg.Model = q
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	_, _ = a.Step(t.Context(), "go")
	if _, err := a.Step(t.Context(), "continue"); err != nil {
		t.Fatal(err)
	}
	reqs := q.reqs()
	msgs := reqs[len(reqs)-1].Messages
	for i, m := range msgs {
		if len(m.ToolCalls) == 0 {
			continue
		}
		if len(msgs) < i+3 || msgs[i+1].ToolCallID != "first" || msgs[i+2].ToolCallID != "second" || msgs[i+2].Content != callNotRun {
			t.Fatalf("after the batch: %+v", msgs[i+1:])
		}
		return
	}
	t.Fatal("the batch is not in the request")
}
