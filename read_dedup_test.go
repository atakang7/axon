package axon

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/session"
)

func TestDedupReadAndStripBlockID(t *testing.T) {
	if got := session.StripBlockID("[#m12]\nhello"); got != "hello" {
		t.Fatalf("stripBlockID = %q, want hello", got)
	}
	if got := session.StripBlockID("plain text"); got != "plain text" {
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
