package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/roster"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/internal/datadir"
)

const agentTelemetryTTL = 60 * time.Second

func (d *Daemon) voiceStore() *roster.LocalStore {
	dir := d.VoiceDir
	if dir == "" {
		dir = datadir.Voice()
	}
	return &roster.LocalStore{
		Dir:      dir,
		Machine:  d.Name,
		PIDAlive: d.PIDAlive,
	}
}

// own refuses a caller from another machine: agents tell only the daemon of
// the machine they are on, and the others ask that one.
func (d *Daemon) own(w http.ResponseWriter, r *http.Request) bool {
	who := caller(r.Context())
	if who.Local && (who.Kind == node.Agent || owner(who)) {
		return true
	}
	http.Error(w, "only an agent on "+d.Name+" says here what it is doing", http.StatusForbidden)
	return false
}

func (d *Daemon) handleAgentRegister(w http.ResponseWriter, r *http.Request) {
	if !d.own(w, r) {
		return
	}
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
	prev, hadPrev := d.agents[card.ID]
	d.agents[card.ID] = card
	d.mu.Unlock()

	changed := !hadPrev ||
		prev.State != card.State ||
		prev.CurrentStep != card.CurrentStep ||
		prev.QuestionID != card.QuestionID ||
		prev.Question != card.Question ||
		prev.Reason != card.Reason ||
		prev.SessionID != card.SessionID ||
		prev.TraceID != card.TraceID

	if d.StateWriter != nil && changed {
		st := state.State(card.State)
		if !state.Valid(st) {
			if card.Busy {
				st = state.Working
			} else {
				st = state.Idle
			}
		}
		stepStart := card.StepStartedAt
		if st == state.Working && card.CurrentStep != "" && stepStart.IsZero() {
			stepStart = card.UpdatedAt
		}
		app := card.Surface
		if app == "" {
			app = "agent"
		}
		d.StateWriter.Record(state.Row{
			AgentID:       card.ID,
			Machine:       card.Machine,
			SessionID:     card.SessionID,
			AgentName:     card.Name,
			App:           app,
			State:         st,
			Step:          card.CurrentStep,
			StepStartedAt: stepStart,
			QuestionID:    card.QuestionID,
			Question:      card.Question,
			Reason:        card.Reason,
			TraceID:       card.TraceID,
			At:            card.UpdatedAt,
		}, card.PID)
	}

	writeJSON(w, card)
}

func (d *Daemon) handleAgentDelete(w http.ResponseWriter, r *http.Request) {
	if !d.own(w, r) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "need agent id", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	prev, had := d.agents[id]
	delete(d.agents, id)
	d.mu.Unlock()
	if d.StateWriter != nil {
		row := state.Row{
			AgentID: id,
			Machine: d.Name,
			State:   state.Done,
			At:      time.Now().UTC(),
		}
		if had {
			row.SessionID = prev.SessionID
			row.AgentName = prev.Name
			row.App = "agent"
		}
		d.StateWriter.Record(row, 0)
	}
	w.WriteHeader(http.StatusNoContent)
}

type stateReportRequest struct {
	state.Row
	PID int `json:"pid,omitempty"`
}

func (d *Daemon) handleStateReport(w http.ResponseWriter, r *http.Request) {
	if !d.own(w, r) {
		return
	}
	var req stateReportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid state report JSON", http.StatusBadRequest)
		return
	}
	if req.Machine == "" {
		req.Machine = d.Name
	}
	if req.AgentID == "" && req.PID > 0 {
		req.AgentID = fmt.Sprintf("%s:%d", req.Machine, req.PID)
	}
	if req.AgentID == "" {
		http.Error(w, "need agent_id or pid", http.StatusBadRequest)
		return
	}
	if d.StateWriter == nil {
		writeJSON(w, req.Row)
		return
	}
	recorded := d.StateWriter.Record(req.Row, req.PID)
	writeJSON(w, recorded)
}

func (d *Daemon) mergedAgents(r *http.Request) []roster.AgentCard {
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

	// 3. Agents that wait for their first message have said nothing yet.
	known := map[int]bool{}
	for _, c := range merged {
		known[c.PID] = true
	}
	for _, pid := range acp.ListDoors() {
		if known[pid] {
			continue
		}
		path, err := acp.DoorPath(pid)
		if err != nil {
			continue
		}
		door, err := net.DialTimeout("unix", path, 200*time.Millisecond)
		if err != nil {
			continue // it left without closing its door
		}
		_ = door.Close()
		id := fmt.Sprintf("%s:%d", d.Name, pid)
		merged[id] = roster.AgentCard{ID: id, PID: pid, Name: "axon", Machine: d.Name, State: "idle", UpdatedAt: now}
	}

	out := make([]roster.AgentCard, 0, len(merged))
	for _, c := range merged {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (d *Daemon) handleAgentsList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, d.mergedAgents(r))
}

func (d *Daemon) handleAgentCmd(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if strings.TrimSpace(id) == "" {
		http.Error(w, "need agent id", http.StatusBadRequest)
		return
	}
	var cmd roster.VoiceCommand
	if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
		http.Error(w, "invalid command JSON", http.StatusBadRequest)
		return
	}
	cards := d.mergedAgents(r)
	card, ok := roster.Resolve(cards, id)
	if !ok {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}
	if card.PID <= 0 {
		http.Error(w, "agent has no live ACP process", http.StatusBadGateway)
		return
	}
	if !d.may(w, r, canSend, devices, "send a message to "+card.ID) {
		return
	}
	sockPath, err := acp.DoorPath(card.PID)
	if err != nil {
		http.Error(w, "agent ACP door unavailable: "+err.Error(), http.StatusBadGateway)
		return
	}
	conn, err := net.DialTimeout("unix", sockPath, 3*time.Second)
	if err != nil {
		// Only fall back to legacy file-backed inbox if the daemon was
		// explicitly configured with a custom VoiceDir (unit test harness).
		if d.VoiceDir != "" {
			reply, serr := d.voiceStore().Send(r.Context(), card, cmd)
			if serr != nil {
				http.Error(w, serr.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, map[string]string{"status": "delivered", "agent": card.ID, "reply": reply})
			return
		}
		http.Error(w, "agent unreachable on ACP door: "+err.Error(), http.StatusBadGateway)
		return
	}

	var replyMu sync.Mutex
	var replyBuf strings.Builder
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	ag, err := acp.Dial(ctx, conn, acp.Window{
		Info: acp.Info{Name: "axon-daemon", Version: "1"},
		Update: func(_ string, u acp.Update) {
			if u.Kind == acp.UpdateAgent {
				if txt := u.Text(); txt != "" {
					replyMu.Lock()
					replyBuf.WriteString(txt)
					replyMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		_ = conn.Close()
		http.Error(w, "ACP handshake failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer ag.Hangup()

	cwd := card.Cwd
	if cwd == "" {
		cwd = d.Folder
	}
	var existingID string
	if sessions, err := ag.Sessions(ctx, cwd); err == nil && len(sessions) > 0 {
		existingID = sessions[0].ID
	}
	// Always Open (session/load if existing, session/new otherwise) so this
	// ACP connection is subscribed to the session's live updates.
	opened, err := ag.Open(ctx, acp.Open{SessionID: existingID, Cwd: cwd})
	if err != nil {
		http.Error(w, "ACP session open failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	sid := opened.SessionID

	// Clear any replayed history from session/load before sending the new prompt.
	replyMu.Lock()
	replyBuf.Reset()
	replyMu.Unlock()

	text := strings.TrimSpace(cmd.Text)
	if _, err := ag.Prompt(ctx, acp.Prompt{
		SessionID: sid,
		Prompt:    []acp.Block{acp.Text(text)},
	}); err != nil {
		http.Error(w, "ACP prompt failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	replyMu.Lock()
	reply := replyBuf.String()
	replyMu.Unlock()
	writeJSON(w, map[string]string{"status": "ok", "agent": card.ID, "reply": reply})
}
