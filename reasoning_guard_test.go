package axon

import (
	"context"
	"strings"
	"testing"
)

func TestReasoningGuardDetectsLoop(t *testing.T) {
	var tripped string
	g := newReasoningGuard(func(r string) { tripped = r })
	chunk := "Wait, let me re-check the index calculation again. If i starts at 0 then offset is i*4+2, wait no maybe i*4+3, let me re-check. "
	for range 20 {
		g.Add(chunk)
	}
	if tripped == "" || !strings.Contains(tripped, "loop") {
		t.Fatalf("expected loop trip, got %q", tripped)
	}
}

func TestReasoningGuardAllowsLongDistinctThinking(t *testing.T) {
	var tripped string
	g := newReasoningGuard(func(r string) { tripped = r })
	for i := range 400 {
		g.Add("distinct step " + strings.Repeat("x", i%17) + " " + string(rune('a'+i%26)) + string(rune('0'+i%10)) + " analyzing unique details of the problem carefully. ")
	}
	if tripped != "" {
		t.Fatalf("expected no trip on distinct reasoning, got %q", tripped)
	}
}

func TestReasoningGuardDisarmsOnAction(t *testing.T) {
	var tripped string
	g := newReasoningGuard(func(r string) { tripped = r })
	g.MarkActed()
	chunk := "Wait, let me re-check the index calculation again. If i starts at 0 then offset is i*4+2, wait no maybe i*4+3, let me re-check. "
	for range 20 {
		g.Add(chunk)
	}
	if tripped != "" {
		t.Fatalf("guard should not trip after MarkActed, got %q", tripped)
	}
}

type guardFakeModel struct {
	calls   int
	efforts []string
}

func (m *guardFakeModel) Complete(ctx context.Context, req Request) (*Msg, error) {
	m.calls++
	m.efforts = append(m.efforts, req.ReasoningEffort)
	if m.calls == 1 {
		// Simulate a reasoning loop that gets cancelled by the guard.
		chunk := "Wait, let me double check this exact same hypothesis over and over again because I am not sure yet whether it is right or wrong. "
		for range 30 {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if req.Stream.Reasoning != nil {
				req.Stream.Reasoning(chunk)
			}
		}
		return &Msg{Role: "assistant", Reasoning: "loop"}, nil
	}
	return &Msg{Role: "assistant", Content: "done"}, nil
}

func TestCompleteWithReasoningGuardRetriesAndRecovers(t *testing.T) {
	m := &guardFakeModel{}
	s := DefaultSettings()
	s.Model.ReasoningEffort = "max"
	a, err := New(Config{Model: m, Settings: s, SystemPrompt: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	msg, err := a.complete(context.Background(), m, Request{
		Messages:        []Msg{{Role: "user", Content: "solve"}},
		ReasoningEffort: "max",
	}, Stream{}, true)
	if err != nil {
		t.Fatalf("expected recovery after guard trip, got err: %v", err)
	}
	if msg.Content != "done" {
		t.Fatalf("unexpected content %q", msg.Content)
	}
	if m.calls != 2 {
		t.Fatalf("expected 2 calls, got %d", m.calls)
	}
	if m.efforts[0] != "max" || m.efforts[1] != "medium" {
		t.Fatalf("expected effort downgrade max -> medium, got %v", m.efforts)
	}
	// A second guard trip in the same session steps down adaptiveEffort to medium.
	m2 := &guardFakeModel{}
	msg, err = a.complete(context.Background(), m2, Request{
		Messages:        []Msg{{Role: "user", Content: "solve 2"}},
		ReasoningEffort: "max",
	}, Stream{}, true)
	if err != nil || msg.Content != "done" {
		t.Fatalf("second recovery failed: err=%v msg=%+v", err, msg)
	}
	if a.adaptiveEffort != "medium" {
		t.Fatalf("expected adaptiveEffort=medium after 2 guard trips, got %q", a.adaptiveEffort)
	}
}

type alwaysLoopFakeModel struct {
	calls   int
	efforts []string
}

func (m *alwaysLoopFakeModel) Complete(ctx context.Context, req Request) (*Msg, error) {
	m.calls++
	m.efforts = append(m.efforts, req.ReasoningEffort)
	chunk := "Wait, let me double check this exact same hypothesis over and over again because I am not sure yet whether it is right or wrong. "
	for range 30 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if req.Stream.Reasoning != nil {
			req.Stream.Reasoning(chunk)
		}
	}
	return &Msg{Role: "assistant", Content: "finished without halt"}, nil
}

func TestCompleteWithReasoningGuardNeverHalts(t *testing.T) {
	m := &alwaysLoopFakeModel{}
	s := DefaultSettings()
	s.Model.ReasoningEffort = "max"
	a, err := New(Config{Model: m, Settings: s, SystemPrompt: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	msg, err := a.complete(context.Background(), m, Request{
		Messages:        []Msg{{Role: "user", Content: "solve"}},
		ReasoningEffort: "max",
	}, Stream{}, true)
	if err != nil {
		t.Fatalf("guard must never halt the agent, got err: %v", err)
	}
	if msg.Content != "finished without halt" {
		t.Fatalf("unexpected content %q", msg.Content)
	}
	if m.calls != 3 {
		t.Fatalf("expected 3 calls (max -> medium -> low disarmed), got %d", m.calls)
	}
	if m.efforts[0] != "max" || m.efforts[1] != "medium" || m.efforts[2] != "low" {
		t.Fatalf("unexpected effort progression: %v", m.efforts)
	}
}

func TestSplitImageResultMulti(t *testing.T) {
	out := imageResultPrefix + "/tmp/a.png\n" + imageResultPrefix + "/tmp/b.png\nImages a.png, b.png are shown to you in the next message."
	text, paths := splitImageResult(out)
	if len(paths) != 2 || paths[0] != "/tmp/a.png" || paths[1] != "/tmp/b.png" {
		t.Fatalf("unexpected paths: %v", paths)
	}
	if !strings.Contains(text, "a.png, b.png") {
		t.Fatalf("unexpected text: %q", text)
	}
}
