package control

import (
	"context"
	"testing"
	"time"
)

// A step of checked work is not a result, also when the user says something new
// just as it ends.
func TestAStepIsNoResultWhenTheUserSpeaksAsItEnds(t *testing.T) {
	ctx := context.Background()
	w := &writer{dir: t.TempDir(), heard: make(chan string, 9)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil })
	defer m.Stop(ctx, "all")
	m.SetProofHook(func(_ context.Context, a AgentState, turn Turn) *WorkCard {
		if turn.Prompt == "write one" {
			if res, err := m.Send(ctx, a.ID, SendRequest{Prompt: "write two", Mode: ModeSteer, Round: true}); err != nil || !res.Interrupted {
				t.Errorf("the new words came too late to test this: %+v %v", res, err)
			}
		}
		return &WorkCard{Headline: turn.Reply}
	})
	a, err := m.Spawn(ctx, SpawnSpec{Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(ctx, a.ID, SendRequest{Prompt: "write one", Round: true}); err != nil {
		t.Fatal(err)
	}
	var cards []WorkCard
	for end := time.Now().Add(5 * time.Second); len(cards) < 2 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		cards, _ = m.ListCards(ctx, false)
	}
	if len(cards) != 2 {
		t.Fatalf("%d cards, want one for each step", len(cards))
	}
	for _, c := range cards {
		if c.Status != CardRound {
			t.Errorf("the user is told of %q", c.Headline)
		}
	}
}

// The clock of a computer can be set back, and on Windows it stands still for
// milliseconds. The result before must not pass for this one.
func TestEveryPieceOfWorkHasItsResultWhateverTheClockSays(t *testing.T) {
	ctx := context.Background()
	w := &writer{dir: t.TempDir(), heard: make(chan string, 9)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil })
	defer m.Stop(ctx, "all")
	m.SetProofHook(func(_ context.Context, _ AgentState, turn Turn) *WorkCard { return &WorkCard{Headline: turn.Reply} })
	a, err := m.Spawn(ctx, SpawnSpec{Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	for n, prompt := range []string{"write one", "write two"} {
		if _, err := m.Send(ctx, a.ID, SendRequest{Prompt: prompt}); err != nil {
			t.Fatal(err)
		}
		var cards []WorkCard
		for end := time.Now().Add(5 * time.Second); len(cards) <= n; time.Sleep(5 * time.Millisecond) {
			if cards, _ = m.ListCards(ctx, false); time.Now().After(end) {
				t.Fatalf("%d results after %q", len(cards), prompt)
			}
		}
		m.mu.Lock()
		for id, c := range m.cards {
			c.CreatedAt = c.CreatedAt.Add(time.Hour)
			m.cards[id] = c
		}
		m.mu.Unlock()
	}
}
