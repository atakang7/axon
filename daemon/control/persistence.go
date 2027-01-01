package control

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/daemon/state"
)

// savedAgent is an agent as it is kept: also what it was asked and has not
// finished, the turn under way first.
type savedAgent struct {
	home.AgentState
	Prompts []savedPrompt `json:"prompts,omitempty"`
}

type savedPrompt struct {
	Prompt string `json:"prompt"`
	Tries  int    `json:"tries,omitempty"`
}

// Resume goes on with the prompts a daemon before this one left unfinished.
func (m *Manager) Resume(ctx context.Context) {
	m.mu.RLock()
	var left []*managedWorker
	for _, w := range m.workers {
		w.mu.Lock()
		if w.handle == nil && len(w.queue) > 0 {
			left = append(left, w)
		}
		w.mu.Unlock()
	}
	m.mu.RUnlock()
	for _, w := range left {
		if err := m.ensureHydrated(ctx, w); err != nil {
			id, _ := w.identity()
			m.emit(home.FleetEvent{Kind: home.EventAgentError, AgentID: id, Summary: clipText(err.Error(), 200)})
		}
	}
}

// EnablePersistence attaches a crash-safe durable state.Store, reloading all
// saved sequence counters and resumable AgentStates.
func (m *Manager) EnablePersistence(st *state.Store) error {
	if st == nil {
		return nil
	}
	snap, err := st.LoadSnapshot()
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.store = st
	if snap.Seq > m.seq.Load() {
		m.seq.Store(snap.Seq)
	}
	if len(snap.Agents) > 0 {
		var savedAgents []savedAgent
		if json.Unmarshal(snap.Agents, &savedAgents) == nil {
			for _, a := range savedAgents {
				if a.Status == home.StatusStopped {
					continue
				}
				if a.Status == home.StatusWorking || a.Status == home.StatusStarting || a.Status == home.StatusInterrupting {
					a.Status = home.StatusIdle
				}
				a.CurrentStep = ""
				a.CurrentTool = ""
				a.QueueDepth = 0
				if a.Runner == "" {
					a.Runner = "axon"
				}
				// Rehydrated dormant worker: wakes and attaches handle on next Send.
				var queue []queuedPrompt
				for _, p := range a.Prompts {
					if p.Tries >= maxTries {
						a.Status, a.LastError = home.StatusError, "cut off "+strconv.Itoa(p.Tries)+" times, so given up: "+clipText(p.Prompt, 200)
						continue
					}
					queue = append(queue, queuedPrompt{prompt: p.Prompt, tries: p.Tries})
				}
				m.workers[a.ID] = &managedWorker{
					state: a.AgentState,
					queue: queue,
					wake:  make(chan struct{}, 1),
					done:  make(chan struct{}),
				}
			}
		}
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) persist() {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()
	m.mu.RLock()
	st := m.store
	if st == nil {
		m.mu.RUnlock()
		return
	}
	ws := make([]*managedWorker, 0, len(m.workers))
	for _, w := range m.workers {
		ws = append(ws, w)
	}
	seq := m.seq.Load()
	m.mu.RUnlock()

	agents := make([]savedAgent, 0, len(ws))
	for _, w := range ws {
		w.mu.Lock()
		a := savedAgent{AgentState: w.state}
		if w.now != nil {
			a.Prompts = append(a.Prompts, savedPrompt{w.now.prompt, w.now.tries})
		}
		for _, q := range w.queue {
			a.Prompts = append(a.Prompts, savedPrompt{q.prompt, q.tries})
		}
		agents = append(agents, a)
		w.mu.Unlock()
	}
	agentsJSON, _ := json.Marshal(agents)
	_ = st.SaveSnapshot(state.Snapshot{
		Seq:       seq,
		Agents:    agentsJSON,
		UpdatedAt: time.Now(),
	})
}
