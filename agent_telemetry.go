package axon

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
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/netx"
	"github.com/atakang7/axon/v2/internal/voice"
)

// agentTelemetry owns live WHO/WHAT/HOW/WHY self-reporting for one Agent.
// It publishes directly to the local axon-node daemon (127.0.0.1:EnvPort) on
// state transitions and a 10s heartbeat, with an atomic local file fallback so
// every surface (TUI, VS Code, ACP, headless, -prompt) is automatically visible
// to `axon voice` and any daemon observer without UI-layer plumbing.
type agentTelemetry struct {
	mu          sync.Mutex
	startedAt   time.Time
	machine     string
	id          string
	busy        bool
	currentStep string
	currentTool string
	lastInput   string
	lastSummary string

	daemonURL string
	voiceDir  string
	http      *http.Client
	notify    chan struct{}
	cancel    context.CancelFunc
	done      chan struct{}
}

func (a *Agent) startTelemetry() {
	if testing.Testing() {
		return
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "local"
	}
	pid := os.Getpid()
	ctx, cancel := context.WithCancel(context.Background())
	t := &agentTelemetry{
		startedAt: time.Now(),
		machine:   host,
		id:        fmt.Sprintf("%s:%d", host, pid),
		daemonURL: fmt.Sprintf("http://127.0.0.1:%d", EnvPort),
		voiceDir:  filepath.Join(filepath.Dir(EnvPath()), "voice"),
		http:      netx.NewClient(netx.Options{Timeout: 1500 * time.Millisecond}),
		notify:    make(chan struct{}, 1),
		cancel:    cancel,
		done:      make(chan struct{}),
	}
	a.telemetry = t

	go func() {
		defer close(t.done)
		// Publish immediately so newly opened agents appear within milliseconds.
		t.publish(ctx, a.TelemetrySnapshot())
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				t.deregister()
				return
			case <-t.notify:
				t.publish(ctx, a.TelemetrySnapshot())
			case <-ticker.C:
				t.publish(ctx, a.TelemetrySnapshot())
			}
		}
	}()
}

func (a *Agent) stopTelemetry() {
	if a.telemetry == nil {
		return
	}
	a.telemetry.cancel()
	select {
	case <-a.telemetry.done:
	case <-time.After(time.Second):
	}
}

func (a *Agent) noteTelemetryStepStart(userInput string) {
	t := a.telemetry
	if t == nil {
		return
	}
	t.mu.Lock()
	t.busy = true
	t.currentStep = "thinking"
	t.currentTool = ""
	t.lastInput = clipTelemetry(userInput, 200)
	t.mu.Unlock()
	t.trigger()
}

func (a *Agent) noteTelemetryTool(toolName string) {
	t := a.telemetry
	if t == nil {
		return
	}
	t.mu.Lock()
	t.currentTool = toolName
	if toolName != "" {
		t.currentStep = "running " + toolName
	} else {
		t.currentStep = "thinking"
	}
	t.mu.Unlock()
	t.trigger()
}

func (a *Agent) noteTelemetryStepEnd(summary string) {
	t := a.telemetry
	if t == nil {
		return
	}
	t.mu.Lock()
	t.busy = false
	t.currentStep = ""
	t.currentTool = ""
	if s := strings.TrimSpace(summary); s != "" {
		t.lastSummary = clipTelemetry(s, 200)
	}
	t.mu.Unlock()
	t.trigger()
}

// TelemetrySnapshot returns the Agent's current WHO/WHAT/HOW/WHY telemetry card.
func (a *Agent) TelemetrySnapshot() voice.AgentCard {
	host, _ := os.Hostname()
	if host == "" {
		host = "local"
	}
	pid := os.Getpid()
	id := fmt.Sprintf("%s:%d", host, pid)

	var (
		startedAt   time.Time
		busy        bool
		currentStep string
		currentTool string
		lastInput   string
		lastSummary string
	)
	if t := a.telemetry; t != nil {
		t.mu.Lock()
		host = t.machine
		id = t.id
		startedAt = t.startedAt
		busy = t.busy
		currentStep = t.currentStep
		currentTool = t.currentTool
		lastInput = t.lastInput
		lastSummary = t.lastSummary
		t.mu.Unlock()
	}

	cwd := ""
	sessionID := ""
	topic := ""
	turn := 0
	var promptTok, compTok, reqs int
	var cost float64
	if a.session != nil {
		cwd = a.session.Dir()
		sessionID = a.session.ID
		topic = a.session.Title
		turn = a.session.Turn
		a.usageMu.Lock()
		promptTok = a.session.PromptTokens
		compTok = a.session.CompletionTokens
		reqs = a.session.Requests
		cost = a.session.Cost
		a.usageMu.Unlock()
	}
	project := filepath.Base(cwd)
	name := strings.TrimSpace(a.settings.Name)
	if name == "" || name == "axon" {
		if project != "" && project != "." && project != string(filepath.Separator) {
			name = project
		} else {
			name = "axon"
		}
	}
	state := "idle"
	if busy {
		state = "working"
	}

	return voice.AgentCard{
		// WHO
		ID:        id,
		PID:       pid,
		Name:      name,
		Machine:   host,
		SessionID: sessionID,
		// WHAT
		Project:     project,
		Cwd:         cwd,
		Model:       modelName(a.model),
		State:       state,
		Busy:        busy,
		CurrentStep: currentStep,
		CurrentTool: currentTool,
		// HOW
		Turn:             turn,
		Requests:         reqs,
		PromptTokens:     promptTok,
		CompletionTokens: compTok,
		CostUSD:          cost,
		StartedAt:        startedAt,
		UpdatedAt:        time.Now(),
		// WHY
		Topic:         topic,
		LastUserInput: lastInput,
		LastSummary:   lastSummary,
	}
}

func (t *agentTelemetry) trigger() {
	select {
	case t.notify <- struct{}{}:
	default:
	}
}

func (t *agentTelemetry) publish(ctx context.Context, card voice.AgentCard) {
	data, err := json.Marshal(card)
	if err != nil {
		return
	}
	// 1. Primary: register with local daemon (127.0.0.1:EnvPort).
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.daemonURL+"/agents/register", bytes.NewReader(data))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, err := t.http.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	// 2. Fallback: atomic local file under voice/agents/<pid>.json.
	if t.voiceDir != "" && card.PID > 0 {
		_ = voice.WriteAtomic(filepath.Join(t.voiceDir, "agents", strconv.Itoa(card.PID)+".json"), data)
	}
}

func (t *agentTelemetry) deregister() {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, t.daemonURL+"/agents/"+url.PathEscape(t.id), nil)
	if err == nil {
		if resp, err := t.http.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	if t.voiceDir != "" {
		_ = os.Remove(filepath.Join(t.voiceDir, "agents", strconv.Itoa(os.Getpid())+".json"))
	}
}

func clipTelemetry(s string, maxLen int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "…"
}
