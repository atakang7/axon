package control

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// cable is a connection that can be pulled out. Work told to "wait" fails
// for as long as it is out.
type cable struct {
	WorkerHandle
	out  *atomic.Bool
	said chan string
}

func (c cable) Step(ctx context.Context, prompt string, tool func(string)) (string, error) {
	c.said <- prompt
	if strings.Contains(prompt, "hello") {
		return "hello", nil
	}
	if c.out.Load() {
		return "", errors.New("no such host")
	}
	return "done", nil
}

func offline(t *testing.T) (*Manager, *atomic.Bool, chan string, AgentState) {
	t.Helper()
	out, said := &atomic.Bool{}, make(chan string, 20)
	m := NewManager("pc", func(_ context.Context, spec SpawnSpec, session string) (WorkerHandle, error) {
		return cable{&fakeWorker{pid: 1, sessionID: session, cfg: spec}, out, said}, nil
	})
	m.SetRunners(who("axon", "claude"))
	m.SetOnline(func(context.Context, string) bool { return !out.Load() })
	m.online.between = time.Millisecond
	st := picked(t, m, SpawnSpec{Name: "a", InitialPrompt: "hello"})
	rest(t, m, st.ID)
	<-said
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, had := m.online.had.Load(st.Runner); had {
			break
		}
		if time.Now().After(end) {
			t.Fatal("nobody looked whether the connection is up")
		}
	}
	out.Store(true)
	return m, out, said, st
}

func waiting(t *testing.T, m *Manager, id string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if st, _ := m.Get(context.Background(), id); st.CurrentStep == "waiting for the connection" && st.Status == StatusWorking {
			return
		}
	}
	t.Fatal("it does not wait for the connection")
}

func TestALostConnectionIsWaitedOut(t *testing.T) {
	m, out, said, a := offline(t)
	if _, err := m.Send(context.Background(), a.ID, SendRequest{Prompt: "build the shop"}); err != nil {
		t.Fatal(err)
	}
	waiting(t, m, a.ID)
	out.Store(false)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if st, _ := m.Get(context.Background(), a.ID); st.Status == StatusIdle && st.Turn == 2 {
			break
		}
	}
	st, _ := m.Get(context.Background(), a.ID)
	if st.Status != StatusIdle || st.LastSummary != "done" || st.Runner != a.Runner {
		t.Errorf("it ended as %+v", st)
	}
	<-said
	if again := <-said; !strings.Contains(again, "See what is there already") || !strings.Contains(again, "build the shop") {
		t.Errorf("it went on with %q", again)
	}
	for _, j := range m.record.jobs {
		if j.Failed != "" {
			t.Errorf("the worker was blamed: %+v", j)
		}
	}
	if cards, _ := m.ListCards(context.Background(), false); len(cards) > 0 && cards[0].Kind == CardError {
		t.Errorf("the user was told of a failure: %+v", cards[0])
	}
}

func TestWaitingForTheConnectionCanBeStoppedAndSteered(t *testing.T) {
	m, _, _, a := offline(t)
	ctx := context.Background()
	send := func(req SendRequest) {
		t.Helper()
		if _, err := m.Send(ctx, a.ID, req); err != nil {
			t.Fatal(err)
		}
	}
	send(SendRequest{Prompt: "build the shop"})
	waiting(t, m, a.ID)
	send(SendRequest{Prompt: "just say hello", Mode: ModeSteer})
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if st, _ := m.Get(ctx, a.ID); st.LastSummary == "hello" && st.Turn == 3 && st.Status == StatusIdle {
			break
		}
		if time.Now().After(end) {
			t.Fatal("new words did not get through")
		}
	}
	send(SendRequest{Prompt: "build the shop"})
	waiting(t, m, a.ID)
	if err := m.Stop(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAConnectionThatWasNeverThereIsAFailure(t *testing.T) {
	m := crew(t, map[string]string{"axon": "step"}, "axon")
	m.SetOnline(func(context.Context, string) bool { return false })
	a := picked(t, m, SpawnSpec{Name: "a", InitialPrompt: "build the shop"})
	if st := rest(t, m, a.ID); st.Status != StatusError {
		t.Errorf("it ended as %+v", st)
	}
}
