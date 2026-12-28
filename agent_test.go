package axon

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/model"
)

func TestUnusableReplyAndToolMarkup(t *testing.T) {
	if r := model.Unusable(nil); r == "" {
		t.Errorf("nil msg should be unusable")
	}
	if r := model.Unusable(&Msg{Role: "assistant", Content: "   "}); r == "" {
		t.Errorf("blank msg should be unusable")
	}
	if r := model.Unusable(&Msg{Role: "assistant", Content: "<tool_call><invoke></tool_call>"}); !strings.Contains(r, "markup") {
		t.Errorf("pure tool markup should be rejected, got %q", r)
	}
	// Prose mentioning tool_calls is valid
	if r := model.Unusable(&Msg{Role: "assistant", Content: "The API returned tool_calls in JSON."}); r != "" {
		t.Errorf("prose mentioning tool_calls should be accepted, got %q", r)
	}
	// ToolCalls present is always usable
	if r := model.Unusable(&Msg{Role: "assistant", ToolCalls: []ToolCall{{ID: "1"}}}); r != "" {
		t.Errorf("msg with ToolCalls should be usable, got %q", r)
	}
}

func TestBackoffForNoOverflow(t *testing.T) {
	capDur := 60 * time.Second
	if got := backoffFor(1, capDur); got != 5*time.Second {
		t.Fatalf("attempt 1 = %v, want 5s", got)
	}
	if got := backoffFor(2, capDur); got != 10*time.Second {
		t.Fatalf("attempt 2 = %v, want 10s", got)
	}
	if got := backoffFor(3, capDur); got != 20*time.Second {
		t.Fatalf("attempt 3 = %v, want 20s", got)
	}
	if got := backoffFor(5, capDur); got != capDur {
		t.Fatalf("attempt 5 = %v, want cap %v", got, capDur)
	}
	// Large attempt must never overflow int64 and wrap below cap
	for _, attempt := range []int{35, 64, 100, 1000} {
		if got := backoffFor(attempt, capDur); got != capDur {
			t.Fatalf("attempt %d = %v, want cap %v", attempt, got, capDur)
		}
	}
}

func TestAgentRetryable(t *testing.T) {
	a := &Agent{settings: DefaultSettings()}

	if a.retryable(nil) {
		t.Errorf("nil should not be retryable")
	}
	if a.retryable(context.Canceled) {
		t.Errorf("context.Canceled should not be retryable")
	}
	for _, err := range []error{
		context.DeadlineExceeded,
		ErrStreamStalled,
		io.EOF,
		io.ErrUnexpectedEOF,
		syscall.ECONNRESET,
		&APIError{Status: 429},
		&APIError{Status: 503},
		&net.OpError{Op: "read", Err: errors.New("reset")},
	} {
		if !a.retryable(err) {
			t.Errorf("expected retryable(%v) = true", err)
		}
	}
	if a.retryable(&APIError{Status: 400}) {
		t.Errorf("HTTP 400 should not be retryable")
	}
}

func TestCompleteWithThinkingOnlyDoesNotStackNotes(t *testing.T) {
	calls := 0
	var seenNoteCounts []int
	m := &funcModel{fn: func(_ context.Context, req Request) (*Msg, error) {
		calls++
		count := 0
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, "your last reply was cut off") {
				count++
			}
		}
		seenNoteCounts = append(seenNoteCounts, count)
		if calls < 3 {
			return &Msg{Role: "assistant", Reasoning: "thinking forever..."}, nil
		}
		return &Msg{Role: "assistant", Content: "done"}, nil
	}}

	s := newTestSession(t)
	a := &Agent{session: s, settings: DefaultSettings()}
	policy := RetryConfig{MaxAttempts: 5, BackoffCap: Duration(time.Millisecond)}

	msg, err := a.completeWith(context.Background(), m, Request{
		Messages: []Msg{{Role: "user", Content: "hi"}},
	}, Stream{}, true, policy)
	if err != nil || msg.Content != "done" {
		t.Fatalf("completeWith = (%+v, %v)", msg, err)
	}
	// Call 1: 0 notes, Call 2: 1 note, Call 3: STILL 1 note (not stacked to 2!)
	if len(seenNoteCounts) != 3 || seenNoteCounts[0] != 0 || seenNoteCounts[1] != 1 || seenNoteCounts[2] != 1 {
		t.Fatalf("thinking-only retry stacked notes: %v, want [0 1 1]", seenNoteCounts)
	}
}

func TestConsecutiveBashProbeCountResetsOnEdit(t *testing.T) {
	s := newTestSession(t)
	s.Append(Msg{Role: "user", Content: "work"})
	s.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 0"})
	s.Append(Msg{Role: "tool", ToolName: toolEdit, Content: "edited"})
	s.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 0"})

	a := &Agent{session: s}
	if got := a.consecutiveBashProbeCount(); got != 1 {
		t.Fatalf("consecutiveBashProbeCount = %d, want 1 (edit should reset streak)", got)
	}
}
