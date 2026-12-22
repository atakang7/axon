package axon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"time"

	"github.com/atakang7/axon/v2/internal/roster"
)

const agentTelemetryTTL = 60 * time.Second

func (d *EnvDaemon) voiceStore() *roster.LocalStore {
	dir := d.VoiceDir
	if dir == "" {
		dir = filepath.Join(filepath.Dir(EnvPath()), "voice")
	}
	return &roster.LocalStore{
		Dir:      dir,
		Machine:  d.Name,
		PIDAlive: d.PIDAlive,
	}
}

func (d *EnvDaemon) handleAgentRegister(w http.ResponseWriter, r *http.Request) {
	var card roster.AgentCard
	if err := json.NewDecoder(r.Body).Decode(&card); err != nil {
		http.Error(w, "invalid agent telemetry JSON", http.StatusBadRequest)
		return
	}
	if card.Machine == "" {
		card.Machine = d.Name
	}
	if card.ID == "" && card.PID > 0 {
		card.ID = fmt.Sprintf("%s:%d", card.Machine, card.PID)
	}
	if card.ID == "" {
		http.Error(w, "need agent id or pid", http.StatusBadRequest)
		return
	}
	if card.Project == "" && card.Cwd != "" {
		card.Project = filepath.Base(card.Cwd)
	}
	if card.Name == "" {
		card.Name = card.Project
	}
	if card.State == "" {
		if card.Busy {
			card.State = "working"
		} else {
			card.State = "idle"
		}
	}
	card.UpdatedAt = time.Now()

	d.mu.Lock()
	if d.agents == nil {
		d.agents = map[string]roster.AgentCard{}
	}
	d.agents[card.ID] = card
	d.mu.Unlock()

	writeJSON(w, card)
}

func (d *EnvDaemon) handleAgentDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "need agent id", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	delete(d.agents, id)
	d.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (d *EnvDaemon) mergedAgents(r *http.Request) []roster.AgentCard {
	now := time.Now()
	merged := map[string]roster.AgentCard{}

	// 1. File-backed local cards (fallback when agent started without daemon).
	if cards, err := d.voiceStore().List(r.Context()); err == nil {
		for _, c := range cards {
			if c.ID != "" {
				merged[c.ID] = c
			}
		}
	}

	// 2. Live telemetry registered directly with this daemon (authoritative).
	d.mu.Lock()
	for id, c := range d.agents {
		if now.Sub(c.UpdatedAt) > agentTelemetryTTL {
			delete(d.agents, id)
			continue
		}
		merged[id] = c
	}
	d.mu.Unlock()

	out := make([]roster.AgentCard, 0, len(merged))
	for _, c := range merged {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (d *EnvDaemon) handleAgentsList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, d.mergedAgents(r))
}
