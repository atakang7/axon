package voice

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
)

// workingPlane is a daemon whose agents the test starts and stops.
type workingPlane struct {
	home.Fleet
	mu     sync.Mutex
	busy   int
	events chan home.FleetEvent
}

func (p *workingPlane) List(context.Context) ([]home.AgentState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []home.AgentState{{ID: "resting", Status: home.StatusIdle}}
	for i := 0; i < p.busy; i++ {
		out = append(out, home.AgentState{ID: "busy", Status: home.StatusWorking})
	}
	return out, nil
}

func (p *workingPlane) Subscribe(context.Context) (<-chan home.FleetEvent, error) {
	return p.events, nil
}

func (p *workingPlane) now(busy int, kind home.EventKind) {
	p.mu.Lock()
	p.busy = busy
	p.mu.Unlock()
	p.events <- home.FleetEvent{Kind: kind}
}

func TestTheIndicatorFollowsWorkingAgents(t *testing.T) {
	p := &workingPlane{busy: 1, events: make(chan home.FleetEvent)}
	shown := make(chan int, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watchWorking(ctx, p, func(n int) { shown <- n })
	want := func(n int) {
		t.Helper()
		select {
		case got := <-shown:
			if got != n {
				t.Fatalf("shows %d working, want %d", got, n)
			}
		case <-time.After(time.Second):
			t.Fatalf("never showed %d working", n)
		}
	}
	want(1) // already working when the voice starts
	p.now(2, home.EventTurnStarted)
	want(2)
	p.now(2, home.EventToolStarted) // no change, nothing shown
	p.now(1, home.EventTurnDone)
	want(1)
	close(p.events) // the daemon died
	want(0)
}

func TestTimerLine(t *testing.T) {
	for label, want := range map[string]string{"": "Your timer is done.", "timer": "Your timer is done.", "tea": "Time's up: tea."} {
		if got := timerLine(label); got != want {
			t.Errorf("timerLine(%q) = %q, want %q", label, got, want)
		}
	}
}
