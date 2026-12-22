package control

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// looker works until told to go on, and answers a question at once.
type looker struct {
	busy
	only *atomic.Bool
}

func (l looker) Look(only bool) { l.only.Store(only) }

func (l looker) Step(ctx context.Context, said string, use func(string)) (string, error) {
	if !l.only.Load() {
		return l.busy.Step(ctx, said, use)
	}
	l.heard <- "asked: " + strings.TrimSuffix(said, justLook)
	return "It reads the price from the file.", nil
}

// A question about a project somebody works in is answered at once, leaves that
// work alone, and what is said to do after it is work that takes its turn.
func TestAQuestionWaitsForNobody(t *testing.T) {
	ctx, shop := context.Background(), t.TempDir()
	b := busy{hearing{make(chan string, 9)}, make(chan bool)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) {
		return looker{b, new(atomic.Bool)}, nil
	})
	defer m.Stop(ctx, "all")
	turns := make(chan Turn, 9)
	m.SetProofHook(func(_ context.Context, st AgentState, t Turn) *WorkCard {
		turns <- t
		return &WorkCard{AgentID: st.ID, Headline: t.Reply, Look: t.Look}
	})
	one, err := m.Spawn(ctx, SpawnSpec{Name: "one", Cwd: shop, InitialPrompt: "build"})
	if err != nil {
		t.Fatal(err)
	}
	hears(t, b.heard, "build")
	two, err := m.Spawn(ctx, SpawnSpec{Name: "two", Cwd: shop, InitialPrompt: "why so slow?", Look: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(two.CurrentStep, "waiting") {
		t.Errorf("a question is said to wait: %q", two.CurrentStep)
	}
	hears(t, b.heard, "asked: why so slow?")
	if got := <-turns; !got.Look {
		t.Error("the answer is not told as one")
	}

	// Put to the one that works, it does not cost it its work.
	aside, err := m.Send(ctx, one.ID, SendRequest{Prompt: "how far is it?", Mode: ModeSteer, Look: true})
	if err != nil || aside.AgentID == one.ID {
		t.Fatalf("the question went to the one at work: %+v %v", aside, err)
	}
	hears(t, b.heard, "asked: how far is it?")
	<-turns

	if _, err := m.Send(ctx, two.ID, SendRequest{Prompt: "ok, do it"}); err != nil {
		t.Fatal(err)
	}
	quiet(t, b.heard)
	b.goOn <- true
	hears(t, b.heard, "ok, do it")
	b.goOn <- true
	for range 2 {
		if got := <-turns; got.Look {
			t.Error("work was taken for a question")
		}
	}
}

// Whoever can't promise to change nothing waits its turn.
func TestAnAgentThatCannotJustLookWaits(t *testing.T) {
	ctx, shop := context.Background(), t.TempDir()
	b := busy{hearing{make(chan string, 9)}, make(chan bool)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return b, nil })
	defer m.Stop(ctx, "all")
	for _, s := range []SpawnSpec{{Name: "one", Cwd: shop, InitialPrompt: "build"}, {Name: "two", Cwd: shop, InitialPrompt: "why?", Look: true}} {
		if _, err := m.Spawn(ctx, s); err != nil {
			t.Fatal(err)
		}
		if s.Name == "one" {
			hears(t, b.heard, "build")
		}
	}
	quiet(t, b.heard)
	b.goOn <- true
	hears(t, b.heard, "why?"+justLook)
}

// A question a restart cut off is simply asked again.
func TestAQuestionIsAskedAgainAfterARestart(t *testing.T) {
	b := busy{hearing{make(chan string, 9)}, make(chan bool)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) {
		return looker{b, new(atomic.Bool)}, nil
	})
	defer m.Stop(context.Background(), "all")
	st, err := m.Spawn(context.Background(), SpawnSpec{Name: "one", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := m.resolve(st.ID)
	w.mu.Lock()
	w.state.Look, w.state.Unfinished = true, "why?"
	w.mu.Unlock()
	m.TellCutOff(nil)
	hears(t, b.heard, "asked: why?")
	time.Sleep(20 * time.Millisecond)
	if cards, _ := m.ListCards(context.Background(), false); len(cards) != 0 {
		t.Errorf("the user was bothered: %+v", cards)
	}
}
