package axon

import (
	"errors"
	"strings"
	"testing"
)

func TestGuardCallRefusesPlaceholderContent(t *testing.T) {
	a := &Agent{}
	tc := ToolCall{ID: "1"}
	tc.Function.Name = "write_file"
	if _, stop := a.guardCall(tc, []byte(`{"path":"b.py","content":"[15919 characters written to b.py; the file on disk is the source of truth]"}`)); !stop {
		t.Fatal("placeholder write was allowed")
	}
	if _, stop := a.guardCall(tc, []byte(`{"path":"b.py","content":"print(1)"}`)); stop {
		t.Fatal("real write was refused")
	}
}

func TestGuardCallCapsEnvFailures(t *testing.T) {
	a := &Agent{}
	tc := ToolCall{ID: "1"}
	tc.Function.Name = "env_list"
	for i := 0; i < envFailCap; i++ {
		if _, stop := a.guardCall(tc, []byte(`{}`)); stop {
			t.Fatalf("refused after %d failures", i)
		}
		a.noteEnvResult("env_list", errors.New("down"))
	}
	if _, stop := a.guardCall(tc, []byte(`{}`)); !stop {
		t.Fatal("not refused after cap")
	}
	a.noteEnvResult("env_list", nil)
	if _, stop := a.guardCall(tc, []byte(`{}`)); stop {
		t.Fatal("still refused after success")
	}
}

func TestRepeatGuard(t *testing.T) {
	var g repeatGuard
	for i := 0; i < repeatLimit; i++ {
		if msg := g.blocked("wait_for", `{"text":"x"}`); msg != "" {
			t.Fatalf("call %d blocked early", i+1)
		}
		g.record("wait_for", `{"text":"x"}`, "timeout")
	}
	if g.blocked("wait_for", `{"text":"x"}`) == "" {
		t.Fatal("third identical call with the same result was not blocked")
	}
	if g.blocked("wait_for", `{"text":"y"}`) != "" {
		t.Error("different arguments blocked")
	}
	g.reset()
	if g.blocked("wait_for", `{"text":"x"}`) != "" {
		t.Error("still blocked after reset")
	}
}

func TestRepeatGuardNewOutputRestarts(t *testing.T) {
	var g repeatGuard
	g.record("bash", "go test", "FAIL a")
	g.record("bash", "go test", "FAIL b")
	g.record("bash", "go test", "FAIL b")
	if g.blocked("bash", "go test") == "" {
		t.Fatal("two identical results in a row should block")
	}
	var h repeatGuard
	h.record("bash", "go test", "FAIL a")
	h.record("bash", "go test", "ok")
	if h.blocked("bash", "go test") != "" {
		t.Error("changed output must not block")
	}
}

func TestDedupReadAndStripBlockID(t *testing.T) {
	if got := stripBlockID("[#m12]\nhello"); got != "hello" {
		t.Fatalf("stripBlockID = %q, want hello", got)
	}
	if got := stripBlockID("plain text"); got != "plain text" {
		t.Fatalf("stripBlockID plain = %q", got)
	}

	body := strings.Repeat("func example() {}\n", 40) // > minDedupBytes
	s := newTestSession(t)
	s.Append(Msg{Role: "user", Content: "read main.go"})
	s.Append(Msg{Role: "tool", ToolName: toolRead, Content: body})
	origID := s.Messages[len(s.Messages)-1].ID

	a := &Agent{session: s, settings: DefaultSettings()}

	// Exact repeat of read -> replaced with pointer to origID
	dup := a.dedupRead(Msg{Role: "tool", ToolName: toolRead, Content: body})
	if !strings.Contains(dup.Content, "#"+origID) || !strings.Contains(dup.Content, "unchanged") {
		t.Fatalf("expected dedup pointer to #%s, got %q", origID, dup.Content)
	}

	// Short reads (< minDedupBytes) are not deduplicated
	short := Msg{Role: "tool", ToolName: toolRead, Content: "short"}
	if got := a.dedupRead(short); got.Content != short.Content {
		t.Fatalf("short read should not be deduped: %q", got.Content)
	}

	// Failed reads are not deduplicated
	failed := Msg{Role: "tool", ToolName: toolRead, Content: body, ToolFailed: true}
	if got := a.dedupRead(failed); got.Content != body {
		t.Fatalf("failed read should not be deduped")
	}

	// Non-read tool is not deduplicated
	other := Msg{Role: "tool", ToolName: toolExec, Content: body}
	if got := a.dedupRead(other); got.Content != body {
		t.Fatalf("non-read tool should not be deduped")
	}
}
