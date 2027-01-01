package control

import (
	"context"
	"testing"
	"time"
)

// scriptedWorker answers every prompt with reply, after calling during.
type scriptedWorker struct {
	fakeWorker
	reply  string
	during func()
}

func (w *scriptedWorker) Step(context.Context, string, func(string)) (string, error) {
	if w.during != nil {
		w.during()
	}
	return w.reply, nil
}

func finishTurn(t *testing.T, w *scriptedWorker, spec SpawnSpec, setup func(*Manager)) []WorkCard {
	t.Helper()
	ctx := context.Background()
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil })
	setup(m)
	defer m.Stop(ctx, "all")
	st, err := m.Spawn(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if got, _ := m.Get(ctx, st.ID); got.Turn == 1 && got.Status == StatusIdle {
			cards, _ := m.ListCards(ctx, false)
			return cards
		}
	}
	t.Fatal("the turn never ended")
	return nil
}

func TestAFinishedTurnTellsTheUser(t *testing.T) {
	w := &scriptedWorker{reply: "## Summary\nThe cart is **blue**.\n- cart.css\n\nTests FAILED on Safari.\nShip it?"}
	cards := finishTurn(t, w, SpawnSpec{Name: "shop", Project: "store", InitialPrompt: "blue cart"}, func(m *Manager) {
		m.SetProjectDir(func(p string) string { return "/code/" + p })
	})
	if len(cards) != 1 {
		t.Fatalf("cards = %+v", cards)
	}
	c := cards[0]
	if c.Headline != "The cart is blue." || c.Question != "Ship it?" || c.Kind != CardDecision || c.VerifyStatus != "fail" {
		t.Errorf("card = %+v", c)
	}
	if c.Project != "store" || c.Cwd != "/code/store" || c.Machine != "pc" {
		t.Errorf("card does not say where the work is: %+v", c)
	}
}

func TestAnAgentsOwnCardIsNotDoubled(t *testing.T) {
	w := &scriptedWorker{reply: "Done."}
	cards := finishTurn(t, w, SpawnSpec{Name: "shop", InitialPrompt: "go"}, func(m *Manager) {
		w.during = func() {
			_, _ = m.PublishCard(context.Background(), WorkCard{AgentID: "shop", Headline: "Mine"})
		}
	})
	if len(cards) != 1 || cards[0].Headline != "Mine" {
		t.Fatalf("cards = %+v", cards)
	}
}

func TestDigestWithoutASentenceNamesTheTask(t *testing.T) {
	for reply, want := range map[string]string{"": "shop — blue cart", "- a\n- b": "shop — blue cart", "# Cart rebuilt": "Cart rebuilt"} {
		if got, _ := digest("shop", "blue cart", reply); got != want {
			t.Errorf("digest(%q) = %q, want %q", reply, got, want)
		}
	}
}
