package axon

import (
	"strings"
	"testing"
)

// A reply that is only thinking ran out of budget: the retry carries a note
// and a larger budget instead of repeating the request that failed.
func TestThinkingOnlyReplyIsRetriedWithMoreBudget(t *testing.T) {
	cfg := noToolsConfig(t)
	model := newQueueModel(
		scriptedReply{msg: &Msg{Role: "assistant", Reasoning: "hmm, let me think about everything..."}},
		scriptedReply{msg: &Msg{Role: "assistant", Content: "done"}},
	)
	cfg.Model = model
	a, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer a.Close()
	msg, err := a.chat(t.Context(), nil)
	if err != nil || msg.Content != "done" {
		t.Fatalf("chat = %+v, %v", msg, err)
	}
	reqs := model.reqs()
	if len(reqs) != 2 {
		t.Fatalf("%d requests, want 2", len(reqs))
	}
	last := reqs[1].Messages[len(reqs[1].Messages)-1]
	if !strings.Contains(last.Content, "cut off while you were still thinking") {
		t.Fatalf("retry carries no note: %+v", last)
	}
	if reqs[1].MaxTokens <= reqs[0].MaxTokens {
		t.Fatalf("retry budget %d not above %d", reqs[1].MaxTokens, reqs[0].MaxTokens)
	}
}

// An error with a status inside a 200 stream goes through the retry policy like
// any HTTP failure.
func TestStreamErrorWithStatusIsRetryable(t *testing.T) {
	if !(&Agent{settings: DefaultSettings()}).retryable(&APIError{Status: 502}) {
		t.Fatal("a 502 inside the stream should be retried")
	}
}
