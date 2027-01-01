package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/roster"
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

func (d *Daemon) handleAgentRegister(w http.ResponseWriter, r *http.Request) {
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

func (d *Daemon) handleAgentDelete(w http.ResponseWriter, r *http.Request) {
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

func (d *Daemon) handleAgentSpawn(w http.ResponseWriter, r *http.Request) {
	var req roster.SpawnRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid spawn JSON", http.StatusBadRequest)
		return
	}
	dir := req.Cwd
	if dir == "" {
		dir = d.Folder
	}
	if req.Project != "" && dir != "" && !filepath.IsAbs(req.Project) {
		cand := filepath.Join(dir, req.Project)
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			dir = cand
		}
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "axon"
	}
	args := []string{"-worker"}
	if req.Fresh {
		args = append(args, "-new")
	}
	if req.NoReasoning {
		args = append(args, "-no-reasoning")
	}
	if strings.TrimSpace(req.Mode) != "" {
		args = append(args, "-mode", strings.TrimSpace(req.Mode))
	}
	if strings.TrimSpace(req.Prompt) != "" {
		args = append(args, "-prompt", req.Prompt)
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	// Its work is not part of the job that once started this daemon.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "TRACEPARENT=") })
	if m := strings.TrimSpace(req.Model); m != "" && !strings.EqualFold(m, "default") && !strings.EqualFold(m, "auto") && !strings.EqualFold(m, "none") {
		cmd.Env = append(cmd.Env, "AXON_MODEL="+m)
	}
	if err := cmd.Start(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	go func() { _ = cmd.Wait() }() // or it stays in the process list after it ends
	card := roster.AgentCard{
		PID:       cmd.Process.Pid,
		Name:      req.Project,
		Machine:   d.Name,
		Surface:   "headless",
		Project:   filepath.Base(dir),
		Cwd:       dir,
		Role:      req.Role,
		Model:     req.Model,
		State:     "working",
		Busy:      true,
		StartedAt: time.Now(),
	}
	writeJSON(w, card)
}
