package axon

import (
	"context"
	"strings"
	"testing"
)

type runawayModel struct {
	calls int
	reqs  []Request
}

func (m *runawayModel) Complete(ctx context.Context, req Request) (*Msg, error) {
	m.calls++
	m.reqs = append(m.reqs, req)
	if m.calls == 1 {
		for range 50 {
			if req.Stream.Reasoning != nil {
				req.Stream.Reasoning(strings.Repeat("x", 10))
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return &Msg{Role: "assistant", Content: "should not reach"}, nil
	}
	return &Msg{Role: "assistant", Content: "acted quickly"}, nil
}

func TestRunawayReasoningGuardCancelsAndRetriesWithNote(t *testing.T) {
	old := maxReasoningChars
	maxReasoningChars = 100
	t.Cleanup(func() { maxReasoningChars = old })

	m := &runawayModel{}
	cfg := noToolsConfig(t)
	cfg.Model = m
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	res, err := a.Step(context.Background(), "build something")
	if err != nil {
		t.Fatalf("Step failed: %v", err)
	}
	if m.calls != 2 {
		t.Fatalf("calls = %d, want 2", m.calls)
	}
	if res.Assistant != "acted quickly" {
		t.Fatalf("assistant = %q, want acted quickly", res.Assistant)
	}
	last := m.reqs[1].Messages[len(m.reqs[1].Messages)-1].Content
	if !strings.Contains(last, "exceeded") {
		t.Fatalf("retry did not carry runaway reasoning note: %q", last)
	}
	if m.reqs[1].ReasoningEffort != "low" {
		t.Fatalf("retry ReasoningEffort = %q, want low", m.reqs[1].ReasoningEffort)
	}
}

func TestRunawayReasoningStepsDownToNoneWhenAlreadyLow(t *testing.T) {
	old := maxReasoningChars
	maxReasoningChars = 100
	t.Cleanup(func() { maxReasoningChars = old })

	m := &runawayModel{}
	cfg := noToolsConfig(t)
	cfg.Model = m
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.settings.Model.ReasoningEffort = "low"

	if _, err := a.Step(context.Background(), "build something"); err != nil {
		t.Fatalf("Step failed: %v", err)
	}
	if m.calls != 2 {
		t.Fatalf("calls = %d, want 2", m.calls)
	}
	if m.reqs[1].ReasoningEffort != "none" {
		t.Fatalf("retry ReasoningEffort = %q, want none when already low", m.reqs[1].ReasoningEffort)
	}
	// After 3 runaways on low within the same turn, subsequent chat calls start at "none" directly.
	a.runawayCount = 3
	m.calls = 1 // next call returns immediately without spiralling
	if _, err := a.chat(context.Background(), nil); err != nil {
		t.Fatalf("chat failed: %v", err)
	}
	if m.reqs[len(m.reqs)-1].ReasoningEffort != "none" {
		t.Fatalf("post-3-runaway ReasoningEffort = %q, want none", m.reqs[len(m.reqs)-1].ReasoningEffort)
	}
}
