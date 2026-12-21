package llm

import (
	"errors"
	"testing"
	"time"
)

func TestTokenEstimatorLearnsAndSharesFreeSuffix(t *testing.T) {
	e := NewTokenEstimator()
	if got := e.BytesPerToken("openai/gpt-4o"); got != DefaultBytesPerToken {
		t.Fatalf("initial = %v, want %v", got, DefaultBytesPerToken)
	}
	// 8000 bytes / 2000 tokens = 4.0 bytes/token.
	e.Observe("openai/gpt-4o:free", 8000, 2000)
	if got := e.BytesPerToken("openai/gpt-4o"); got != 4.0 {
		t.Fatalf("after observe = %v, want 4.0", got)
	}
	if tok := e.Tokens("openai/gpt-4o", 4000); tok != 1081 {
		t.Fatalf("Tokens(4000) = %d, want 1081", tok)
	}
}

func TestThrottleGuard(t *testing.T) {
	var g ThrottleGuard
	now := time.Now()
	if g.Delay(7*time.Second, now) != 7*time.Second {
		t.Fatal("expected unthrottled delay 7s")
	}
	g.Mark(now, 2*time.Minute)
	if g.Delay(7*time.Second, now.Add(time.Minute)) != 0 {
		t.Fatal("expected 0 delay while throttled")
	}
	if g.Delay(7*time.Second, now.Add(3*time.Minute)) != 7*time.Second {
		t.Fatal("expected delay restored after quiet window")
	}
}

func TestBudgetMeter(t *testing.T) {
	m := NewBudgetMeter(1.0, 0.4)
	if err := m.Check(); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	m.Add(0.6)
	if !errors.Is(m.Check(), ErrBudget) {
		t.Fatalf("expected ErrBudget, got %v", m.Check())
	}
	if m.Spent() != 0.6 {
		t.Fatalf("Spent = %v, want 0.6", m.Spent())
	}
}
