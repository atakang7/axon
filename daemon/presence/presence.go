// Package presence shows a running agent to the rest of the user's machines: it
// registers the agent with the daemon here on state changes and
// every 10 s, with an atomic local file as fallback, so every surface (TUI, VS
// Code, ACP, headless, -prompt) is visible to `axon voice` and any daemon.
package presence

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/roster"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/datadir"
	axon "github.com/atakang7/axon/v2/runtime"
)

const heartbeat = 10 * time.Second

type publisher struct {
	startedAt time.Time
	machine   string
	id        string
	daemonURL string
	voiceDir  string
	http      *http.Client

	mu     sync.Mutex
	latest axon.Activity
	begun  bool
	ended  bool

	notify chan struct{}
	cancel context.CancelFunc
	done   chan struct{}
}

// Announce returns the axon.Config.OnActivity of one agent. Publishing starts
// with the first report and stops with the one marked Ended, which waits up to
// a second for the agent to be taken off the list.
func Announce(keys *trust.Keys) func(axon.Activity) {
	host, _ := os.Hostname()
	if host == "" {
		host = "local"
	}
	p := &publisher{
		machine:   host,
		id:        fmt.Sprintf("%s:%d", host, os.Getpid()),
		daemonURL: trust.URL(client.LocalAddr()),
		voiceDir:  datadir.Voice(),
		http:      keys.Client(1500 * time.Millisecond),
		notify:    make(chan struct{}, 1),
		done:      make(chan struct{}),
	}
	return p.note
}

func (p *publisher) note(a axon.Activity) {
	p.mu.Lock()
	if p.ended || (a.Ended && !p.begun) {
		p.mu.Unlock()
		return
	}
	first := !p.begun
	changed := a.Busy != p.latest.Busy ||
		a.State != p.latest.State ||
		a.Step != p.latest.Step ||
		a.QuestionID != p.latest.QuestionID ||
		a.Reason != p.latest.Reason
	p.latest, p.begun, p.ended = a, true, a.Ended
	if first {
		var ctx context.Context
		ctx, p.cancel = context.WithCancel(context.Background())
		p.startedAt = time.Now()
		go p.run(ctx)
	}
	p.mu.Unlock()

	if a.Ended {
		p.cancel()
		select {
		case <-p.done:
		case <-time.After(time.Second):
		}
		return
	}
	// Any state or step transition goes out immediately.
	if changed && !first {
		select {
		case p.notify <- struct{}{}:
		default:
		}
	}
}

func (p *publisher) run(ctx context.Context) {
	defer close(p.done)
	// Publish immediately so newly opened agents appear within milliseconds.
	p.publish(ctx, p.card())
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			p.deregister()
			return
		case <-p.notify:
		case <-ticker.C:
		}
		p.publish(ctx, p.card())
	}
}

func (p *publisher) card() roster.AgentCard {
	p.mu.Lock()
	a, startedAt := p.latest, p.startedAt
	p.mu.Unlock()

	project := filepath.Base(a.Dir)
	name := strings.TrimSpace(a.Name)
	if name == "" || name == "axon" {
		if project != "" && project != "." && project != string(filepath.Separator) {
			name = project
		} else {
			name = "axon"
		}
	}
	st, step := a.State, a.Step
	if st == "" {
		if a.Busy {
			st = "working"
		} else {
			st = "idle"
		}
	}
	if st == "working" && step == "" {
		step = "thinking"
	}
	return roster.AgentCard{
		// WHO
		ID:        p.id,
		PID:       os.Getpid(),
		Name:      name,
		Machine:   p.machine,
		Surface:   axon.AppName(),
		SessionID: a.SessionID,
		// WHAT
		Project:       project,
		Cwd:           a.Dir,
		Model:         a.Model,
		State:         st,
		Busy:          a.Busy,
		CurrentStep:   step,
		StepStartedAt: a.StepStartedAt,
		QuestionID:    a.QuestionID,
		Question:      a.Question,
		Reason:        a.Reason,
		TraceID:       a.TraceID,
		// HOW
		Turn:             a.Turn,
		Requests:         a.Requests,
		PromptTokens:     a.PromptTokens,
		CompletionTokens: a.CompletionTokens,
		CostUSD:          a.Cost,
		StartedAt:        startedAt,
		UpdatedAt:        time.Now(),
		// WHY
		Topic:         a.Title,
		LastUserInput: clip(a.LastInput, 200),
	}
}

func (p *publisher) stateRow() state.Row {
	p.mu.Lock()
	a := p.latest
	p.mu.Unlock()

	st := state.State(a.State)
	if !state.Valid(st) {
		switch {
		case a.Ended:
			st = state.Done
		case a.Busy:
			st = state.Working
		default:
			st = state.Idle
		}
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = filepath.Base(a.Dir)
	}
	app := axon.AppName()
	if app == "" {
		app = "axon"
	}
	return state.Row{
		AgentID:       p.id,
		Machine:       p.machine,
		SessionID:     a.SessionID,
		AgentName:     name,
		App:           app,
		State:         st,
		Step:          a.Step,
		StepStartedAt: a.StepStartedAt,
		QuestionID:    a.QuestionID,
		Question:      a.Question,
		Reason:        a.Reason,
		TraceID:       a.TraceID,
		At:            time.Now().UTC(),
	}
}

// Report sends one state transition to a local daemon's /v1/state/report endpoint.
func Report(ctx context.Context, daemonURL string, httpClient *http.Client, row state.Row, pid int) {
	if daemonURL == "" || httpClient == nil || row.AgentID == "" {
		return
	}
	payload := struct {
		state.Row
		PID int `json:"pid,omitempty"`
	}{Row: row, PID: pid}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(daemonURL, "/")+"/v1/state/report", bytes.NewReader(data))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if resp, err := httpClient.Do(req); err == nil {
		resp.Body.Close()
	}
}

func (p *publisher) publish(ctx context.Context, card roster.AgentCard) {
	data, err := json.Marshal(card)
	if err != nil {
		return
	}
	// 1. Primary: register with local daemon (which records live state rows).
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.daemonURL+"/agents/register", bytes.NewReader(data))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, err := p.http.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	// 2. Fallback: atomic local file under voice/agents/<pid>.json.
	if p.voiceDir != "" && card.PID > 0 {
		_ = roster.WriteAtomic(filepath.Join(p.voiceDir, "agents", strconv.Itoa(card.PID)+".json"), data)
	}
}

func (p *publisher) deregister() {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, p.daemonURL+"/agents/"+url.PathEscape(p.id), nil)
	if err == nil {
		if resp, err := p.http.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	if p.voiceDir != "" {
		_ = os.Remove(filepath.Join(p.voiceDir, "agents", strconv.Itoa(os.Getpid())+".json"))
	}
}

func clip(s string, maxLen int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "…"
}
