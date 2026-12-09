package axon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBrotherSpecRunsInBackground(t *testing.T) {
	a := &Agent{session: &Session{}}
	a.watch.reset()
	slow := Tool{Name: "mentor__brother", Fn: func(ctx context.Context, in json.RawMessage) (string, error) {
		time.Sleep(150 * time.Millisecond)
		return "# Brothers Responded\nCRITERIA: x", nil
	}}
	tc := ToolCall{ID: "c1"}
	tc.Function.Name = slow.Name
	if !a.asyncBrother(tc.Function.Name, tc.ID) {
		t.Fatal("the first brother call must run in the background")
	}
	if a.asyncBrother(tc.Function.Name, "memory-1") {
		t.Fatal("memory calls stay synchronous")
	}
	began := time.Now()
	if got := a.startBrother(context.Background(), slow, tc, json.RawMessage(`{}`)); got != brotherPendingMsg || time.Since(began) > 50*time.Millisecond {
		t.Fatalf("start blocked or wrong placeholder: %q", got)
	}
	if a.asyncBrother(tc.Function.Name, "c2") {
		t.Fatal("only the first call goes to the background")
	}
	if a.brotherAnswer(context.Background(), false) != "" {
		t.Fatal("no answer before brother is done")
	}
	if ans := a.brotherAnswer(context.Background(), true); !strings.Contains(ans, "CRITERIA: x") {
		t.Fatalf("answer = %q", ans)
	}
	if a.brotherAnswer(context.Background(), true) != "" {
		t.Fatal("the answer is delivered once")
	}
}
