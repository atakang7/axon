package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

type runBuilder struct {
	s *Session
	n int
}

func (b *runBuilder) call(name string, args map[string]any, result string, failed bool) {
	b.n++
	id := fmt.Sprintf("c%d", b.n)
	raw, _ := json.Marshal(args)
	tc := ToolCall{ID: id, Type: "function"}
	tc.Function.Name, tc.Function.Arguments = name, string(raw)
	b.s.Append(Msg{Role: "assistant", ToolCalls: []ToolCall{tc}})
	b.s.Append(Msg{Role: "tool", ToolCallID: id, ToolName: name, Content: result, ToolFailed: failed})
}

func (b *runBuilder) user(text string)      { b.s.Append(Msg{Role: "user", Content: text}) }
func (b *runBuilder) assistant(text string) { b.s.Append(Msg{Role: "assistant", Content: text}) }

func newRunBuilder(t *testing.T) *runBuilder {
	s := newTestSession(t)
	s.Append(Msg{Role: "system", Content: "system prompt"})
	return &runBuilder{s: s}
}

// openRunTail adds a current run long enough that the tail rule does not
// protect the closed runs under test.
func (b *runBuilder) openRunTail() {
	b.user("next request")
	for i := 0; i < 4; i++ {
		b.call(toolSearch, map[string]any{"pattern": fmt.Sprintf("p%d", i)}, "no match", false)
	}
}

func bigHistory(t *testing.T, runs int) *runBuilder {
	b := newRunBuilder(t)
	for r := 0; r < runs; r++ {
		b.user(fmt.Sprintf("request %d", r))
		for i := 0; i < 6; i++ {
			b.call(toolRead, map[string]any{"path": fmt.Sprintf("f%d_%d.go", r, i)}, strings.Repeat("source line\n", 600), false)
		}
		b.call(toolWrite, map[string]any{"path": fmt.Sprintf("out%d.go", r), "mode": "save", "content": strings.Repeat("generated\n", 1500)}, "ok", false)
		b.assistant(fmt.Sprintf("done %d", r))
	}
	b.openRunTail()
	return b
}

func TestGovernorBringsAStuckSessionUnderBudgetWithoutAModelCall(t *testing.T) {
	resetMeter(t)
	b := bigHistory(t, 200)
	reviews := 0
	model := funcModel{fn: func(context.Context, Request) (*Msg, error) {
		reviews++
		return nil, fmt.Errorf("no model in the critical path")
	}}
	var events []Event
	a := &Agent{session: b.s, model: model, settings: Settings{Pruner: PrunerSettings{Mode: PruneModerate}}.WithDefaults(),
		onEvent: func(_ context.Context, e Event) { events = append(events, e) }}
	before, _ := requestInputTokens(Request{Messages: b.s.ContextMessages(-1)}, "")
	if before <= HardContextLimit*3 {
		t.Fatalf("fixture too small: %d", before)
	}
	start := time.Now()
	if err := a.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	after, _ := requestInputTokens(Request{Messages: b.s.ContextMessages(-1)}, "")
	if after > contextTarget(HardContextLimit) || reviews != 0 || time.Since(start) > 2*time.Minute {
		t.Fatalf("before %d after %d reviews %d in %s", before, after, reviews, time.Since(start))
	}
	pruned := false
	for _, e := range events {
		pruned = pruned || (e.Kind == KindPruneEnd && e.Prune.After < e.Prune.Before)
	}
	if !pruned {
		t.Fatal("no prune_end reported the reduction")
	}
	// Persisted: a reload sees the same folded view.
	reloaded := LoadOrCreateSessionAt(b.s.Path())
	if again, _ := requestInputTokens(Request{Messages: reloaded.ContextMessages(-1)}, ""); again != after {
		t.Fatalf("folding was not persisted: %d vs %d", again, after)
	}
}

func TestGovernorParksTheCurrentRunWhenItAloneIsOverBudget(t *testing.T) {
	resetMeter(t)
	b := newRunBuilder(t)
	b.user("one enormous task")
	for i := 0; i < 30; i++ {
		b.call(toolRead, map[string]any{"path": fmt.Sprintf("big%d.go", i)}, strings.Repeat("payload ", 2000), false)
	}
	for i := 0; i < 3; i++ {
		b.call(toolSearch, map[string]any{"pattern": fmt.Sprint(i)}, "none", false)
	}
	a := &Agent{session: b.s, settings: Settings{}.WithDefaults()}
	if err := a.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := requestInputTokens(Request{Messages: b.s.ContextMessages(-1)}, ""); n > HardContextLimit {
		t.Fatalf("still over budget: %d", n)
	}
	if b.s.Messages[len(b.s.Messages)-1].Parked {
		t.Fatal("the tail was parked")
	}
}
