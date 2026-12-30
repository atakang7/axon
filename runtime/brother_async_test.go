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

func TestBrotherSyncAfterWriteAndWaitPending(t *testing.T) {
	b := newRunBuilder(t)
	b.user("fix bug")
	b.call(toolWrite, map[string]any{"path": "a.go", "content": "package a"}, "saved", false)
	a := &Agent{session: b.s}
	a.watch.reset()
	if a.asyncBrother("mentor__brother", "c1") {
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
	a.startBrother(context.Background(), slow, tc, json.RawMessage(`{}`))
	a.waitBrotherPending(context.Background())
	if !done {
		t.Fatal("waitBrotherPending returned before in-flight brother finished")
	}
}
