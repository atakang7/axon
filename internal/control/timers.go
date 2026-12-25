package control

import (
	"context"
	"errors"
	"time"

	"github.com/atakang7/axon/v2/internal/timers"
)

// KindTimer marks a timer in the list of what is under way. It is started and
// stopped like an agent; "" is an agent.
const KindTimer = "timer"

// ErrNoTimer is a timer that cannot be set.
var ErrNoTimer = errors.New("no timer was set")

// SetTimers puts the timers kept here into the one list.
func (m *Manager) SetTimers(t *timers.Store) {
	m.mu.Lock()
	m.timers = t
	m.mu.Unlock()
}

func (m *Manager) timersKept() *timers.Store {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.timers
}

func (m *Manager) startTimer(ctx context.Context, spec SpawnSpec) (AgentState, error) {
	kept := m.timersKept()
	if kept == nil {
		return AgentState{}, errors.New("control: timers cannot be kept here")
	}
	t, err := kept.SetEvery(ctx, time.Duration(min(spec.Seconds, 1<<30))*time.Second, spec.Name, spec.Every)
	if err != nil {
		return AgentState{}, errors.Join(ErrNoTimer, err)
	}
	return m.timerState(t), nil
}

func (m *Manager) timerStates(ctx context.Context) []AgentState {
	kept := m.timersKept()
	if kept == nil {
		return nil
	}
	all, _ := kept.List(ctx)
	out := make([]AgentState, len(all))
	for i, t := range all {
		out[i] = m.timerState(t)
	}
	return out
}

func (m *Manager) timerState(t timers.Timer) AgentState {
	when := "rings in " + time.Until(t.FiresAt).Round(time.Second).String()
	if time.Until(t.FiresAt) > time.Hour {
		when = "rings at " + clock(t.FiresAt)
	} else if now := time.Now(); !t.FiresAt.After(now) {
		when = "was due " + timers.When(t.FiresAt, now) + ", the user has not heard it yet"
	}
	return AgentState{Kind: KindTimer, ID: t.ID, Name: t.Label, Machine: m.machine, Status: StatusWaiting,
		FiresAt: t.FiresAt, Every: t.Every, CurrentStep: when + timers.Then(t.Every)}
}

// stopTimer stops the timers with this ID or name and says whether there were any.
func (m *Manager) stopTimer(ctx context.Context, which string) (bool, error) {
	kept := m.timersKept()
	if kept == nil {
		return false, nil
	}
	n, err := kept.Cancel(ctx, which)
	return n > 0, err
}
