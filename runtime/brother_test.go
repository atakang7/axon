package axon

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/runtime/playbook"
)

func TestBrotherSpecRunsInBackground(t *testing.T) {
	a := &Agent{session: &Session{}}
	a.crew().watch.reset()
	slow := Tool{Name: "mentor__brother", Fn: func(ctx context.Context, in json.RawMessage) (string, error) {
		time.Sleep(150 * time.Millisecond)
		return "# Brothers Responded\nCRITERIA: x", nil
	}}
	tc := ToolCall{ID: "c1"}
	tc.Function.Name = slow.Name
	if !a.crew().asyncBrother(tc.Function.Name, tc.origin) {
		t.Fatal("the first brother call must run in the background")
	}
	if a.crew().asyncBrother(tc.Function.Name, fromMemory) {
		t.Fatal("memory calls stay synchronous")
	}
	began := time.Now()
	if got := a.crew().startBrother(context.Background(), slow, tc, json.RawMessage(`{}`)); got != playbook.BrotherPending || time.Since(began) > 50*time.Millisecond {
		t.Fatalf("start blocked or wrong placeholder: %q", got)
	}
	if a.crew().asyncBrother(tc.Function.Name, fromModel) {
		t.Fatal("only the first call goes to the background")
	}
	if a.crew().brotherAnswer(context.Background(), false) != "" {
		t.Fatal("no answer before brother is done")
	}
	if ans := a.crew().brotherAnswer(context.Background(), true); !strings.Contains(ans, "CRITERIA: x") {
		t.Fatalf("answer = %q", ans)
	}
	if a.crew().brotherAnswer(context.Background(), true) != "" {
		t.Fatal("the answer is delivered once")
	}
}

func TestBrotherSyncAfterWriteAndWaitPending(t *testing.T) {
	b := newRunBuilder(t)
	b.user("fix bug")
	b.call(toolWrite, map[string]any{"path": "a.go", "content": "package a"}, "saved", false)
	a := &Agent{session: b.s}
	a.crew().watch.reset()
	if a.crew().asyncBrother("mentor__brother", fromModel) {
		t.Fatal("mid-run brother call after writes must run synchronously")
	}
	done := false
	slow := Tool{Name: "mentor__brother", Fn: func(ctx context.Context, in json.RawMessage) (string, error) {
		time.Sleep(60 * time.Millisecond)
		done = true
		return "ok", nil
	}}
	tc := ToolCall{ID: "c2"}
	tc.Function.Name = slow.Name
	a.crew().startBrother(context.Background(), slow, tc, json.RawMessage(`{}`))
	a.crew().waitBrotherPending(context.Background())
	if !done {
		t.Fatal("waitBrotherPending returned before in-flight brother finished")
	}
}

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
