package control

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

type hearing struct{ heard chan string }

func (hearing) PID() int { return 1 }
func (h hearing) Step(_ context.Context, said string, _ func(string)) (string, error) {
	h.heard <- said
	return "ok", nil
}
func (hearing) Interrupt() bool             { return true }
func (hearing) Configure(ConfigPatch) error { return nil }
func (hearing) Close() error                { return nil }

// What the user told Axon once reaches every agent: once, and again only when
// it changed. What the user is shown as their own words stays their own words.
func TestAnAgentKnowsWhatTheUserToldAxon(t *testing.T) {
	ctx := context.Background()
	h := hearing{make(chan string, 1)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return h, nil })
	defer m.Stop(ctx, "all")
	var mu sync.Mutex
	known := "likes blue\n"
	m.SetKnown(func() string { mu.Lock(); defer mu.Unlock(); return known })
	hear := func() string {
		select {
		case s := <-h.heard:
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("the agent was told nothing")
			return ""
		}
	}
	a, err := m.Spawn(ctx, SpawnSpec{Name: "a", InitialPrompt: "build"})
	if err != nil {
		t.Fatal(err)
	}
	if s := hear(); !strings.Contains(s, "likes blue") || !strings.HasSuffix(s, "build") {
		t.Errorf("first: %q", s)
	}
	say := func(p string) string {
		if _, err := m.Send(ctx, a.ID, SendRequest{Prompt: p, Mode: ModeQueue}); err != nil {
			t.Fatal(err)
		}
		return hear()
	}
	if s := say("more"); s != "more" {
		t.Errorf("told twice: %q", s)
	}
	mu.Lock()
	known = "likes green\n"
	mu.Unlock()
	if s := say("again"); !strings.Contains(s, "likes green") {
		t.Errorf("a change was not told: %q", s)
	}
	list, _ := m.List(ctx)
	if len(list) != 1 || list[0].LastUserInput != "again" {
		t.Errorf("shown as the user's words: %+v", list)
	}
}
