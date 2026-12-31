package control

import (
	"encoding/json"
	"time"

	"github.com/atakang7/axon/v2/env/state"
)

// EnablePersistence attaches a crash-safe durable state.Store, reloading all
// saved WorkCards, sequence counters, focused card, and resumable AgentStates.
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
	m.focusedCardID = snap.FocusedCardID
	m.cyclesRaw = snap.Cycles
	if len(snap.Cards) > 0 {
		var savedCards []WorkCard
		if json.Unmarshal(snap.Cards, &savedCards) == nil {
			if m.cards == nil {
				m.cards = map[string]WorkCard{}
			}
			for _, c := range savedCards {
				m.cards[c.ID] = c
			}
		}
	}
	if len(snap.Agents) > 0 {
		var savedAgents []AgentState
		if json.Unmarshal(snap.Agents, &savedAgents) == nil {
			for _, a := range savedAgents {
				if a.Status == StatusStopped {
					continue
				}
				if a.Status == StatusWorking || a.Status == StatusStarting || a.Status == StatusInterrupting {
					a.Status = StatusIdle
				}
				a.CurrentStep = ""
				a.CurrentTool = ""
				a.QueueDepth = 0
				if a.Runner == "" {
					a.Runner = "axon"
				}
				// Rehydrated dormant worker: wakes and attaches handle on next Send/ReplyCard.
				m.workers[a.ID] = &managedWorker{
					state: a,
					wake:  make(chan struct{}, 1),
					done:  make(chan struct{}),
				}
			}
		}
	}
	for _, raw := range st.RecentEvents(300) {
		var ev FleetEvent
		if json.Unmarshal(raw, &ev) == nil && ev.Kind != "" {
			m.history = append(m.history, ev)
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
	cards := make([]WorkCard, 0, len(m.cards))
	for _, c := range m.cards {
		cards = append(cards, c)
	}
	focused := m.focusedCardID
	cyclesRaw := append(json.RawMessage(nil), m.cyclesRaw...)
	seq := m.seq.Load()
	m.mu.RUnlock()

	agents := make([]AgentState, 0, len(ws))
	for _, w := range ws {
		w.mu.Lock()
		agents = append(agents, w.state)
		w.mu.Unlock()
	}
	agentsJSON, _ := json.Marshal(agents)
	cardsJSON, _ := json.Marshal(cards)
	_ = st.SaveSnapshot(state.Snapshot{
		Seq:           seq,
		FocusedCardID: focused,
		Agents:        agentsJSON,
		Cards:         cardsJSON,
		Cycles:        cyclesRaw,
		UpdatedAt:     time.Now(),
	})
}

// SaveCyclesBlob persists external Cycle Engine state inside the same atomic snapshot.
func (m *Manager) SaveCyclesBlob(raw json.RawMessage) {
	m.mu.Lock()
	m.cyclesRaw = append(json.RawMessage(nil), raw...)
	m.mu.Unlock()
	m.persist()
}

// LoadCyclesBlob returns any persisted Cycle Engine JSON snapshot.
func (m *Manager) LoadCyclesBlob() json.RawMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append(json.RawMessage(nil), m.cyclesRaw...)
}
