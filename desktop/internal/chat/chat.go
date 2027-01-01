// Package chat drives live Axon agents directly over ACP (acp.Start for new
// child agents, acp.Dial over acp.DoorPath for live agents). It holds no agent
// logic, model calls, or permission decisions — only session transport and
// transcript projection for the UI.
package chat

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
)

// OpenRequest describes how to start a new agent or reopen an existing session.
type OpenRequest struct {
	Cwd       string `json:"cwd"`
	AgentYAML string `json:"agent_yaml,omitempty"` // optional path to axon.yaml
	SessionID string `json:"session_id,omitempty"` // non-empty to reopen via session/load
	PID       int    `json:"pid,omitempty"`        // non-empty to dial an already-running local agent door
}

// ToolCallView is one tool call inside a chat transcript.
type ToolCallView struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Kind     string `json:"kind,omitempty"`
	Status   string `json:"status,omitempty"`
	Input    string `json:"input,omitempty"`
	Output   string `json:"output,omitempty"`
	Location string `json:"location,omitempty"`
}

// MessageView is one entry in the chat transcript.
type MessageView struct {
	ID   string        `json:"id"`
	Role string        `json:"role"` // "user", "agent", "thought", "tool", "system"
	Text string        `json:"text,omitempty"`
	Tool *ToolCallView `json:"tool,omitempty"`
	At   string        `json:"at,omitempty"`
}

// ACPQuestion is an in-band permission request from an ACP agent.
type ACPQuestion struct {
	ConnID     string       `json:"conn_id"`
	QuestionID string       `json:"question_id"`
	SessionID  string       `json:"session_id"`
	Title      string       `json:"title"`
	Input      string       `json:"input,omitempty"`
	Options    []acp.Answer `json:"options"`
}

// SessionState is the full UI snapshot of one open chat connection.
type SessionState struct {
	ConnID    string        `json:"conn_id"`
	SessionID string        `json:"session_id"`
	Cwd       string        `json:"cwd"`
	AgentYAML string        `json:"agent_yaml,omitempty"`
	AgentName string        `json:"agent_name,omitempty"`
	PID       int           `json:"pid,omitempty"`
	Busy      bool          `json:"busy"`
	Closed    bool          `json:"closed"`
	Error     string        `json:"error,omitempty"`
	Messages  []MessageView `json:"messages"`
	CostUSD   float64       `json:"cost_usd,omitempty"`
	Tokens    int           `json:"tokens,omitempty"`
	Pending   []ACPQuestion `json:"pending"`
}

// Event is pushed to the UI as the agent streams text, thoughts, tool calls,
// or permission requests.
type Event struct {
	Type     string        `json:"type"` // "snapshot", "done", "error", "question", "closed"
	ConnID   string        `json:"conn_id"`
	State    *SessionState `json:"state,omitempty"`
	Question *ACPQuestion  `json:"question,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	Error    string        `json:"error,omitempty"`
}

// Manager owns all active ACP connections for the desktop window.
type Manager struct {
	AxonBin  string // path to axon executable (auto-resolved if empty)
	ExtraEnv []string
	OnEvent  func(Event)

	baseArgs []string // overrides default ["window"] in unit tests
	mu       sync.Mutex
	conns    map[string]*managedConn
}

func (m *Manager) acpArgs(agentYAML string) []string {
	args := []string{"window"}
	if len(m.baseArgs) > 0 {
		args = append([]string(nil), m.baseArgs...)
	}
	if agentYAML != "" {
		args = append(args, "-agent", agentYAML)
	}
	return args
}

type managedConn struct {
	mu        sync.Mutex
	id        string
	agent     *acp.Agent
	state     SessionState
	cancelRun context.CancelFunc
	toolIndex map[string]int // toolCallId -> index in state.Messages
	asks      map[string]chan string
}

// NewManager creates an ACP chat manager.
func NewManager(axonBin string, onEvent func(Event)) *Manager {
	return &Manager{
		AxonBin: axonBin,
		OnEvent: onEvent,
		conns:   map[string]*managedConn{},
	}
}

func (m *Manager) resolveBin() (string, error) {
	if strings.TrimSpace(m.AxonBin) != "" {
		return m.AxonBin, nil
	}
	if p := strings.TrimSpace(os.Getenv("AXON_BIN")); p != "" {
		return p, nil
	}
	// Check beside the desktop executable first, then PATH.
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, name := range []string{"axon.exe", "axon"} {
			cand := filepath.Join(dir, name)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, nil
			}
		}
	}
	return exec.LookPath("axon")
}

// ListSessions asks an axon ACP agent for all saved sessions (across Terminal,
// VS Code, Mobile, and Desktop). Empty cwd lists sessions across all folders.
func (m *Manager) ListSessions(ctx context.Context, cwd string) ([]acp.Session, error) {
	// If we already have a live connection, reuse it for speed.
	m.mu.Lock()
	var existing *acp.Agent
	for _, c := range m.conns {
		c.mu.Lock()
		if !c.state.Closed && c.agent != nil && c.agent.Lists {
			existing = c.agent
		}
		c.mu.Unlock()
		if existing != nil {
			break
		}
	}
	m.mu.Unlock()

	if existing != nil {
		return existing.Sessions(ctx, cwd)
	}

	// Otherwise start a short-lived `axon window` to query session/list.
	bin, err := m.resolveBin()
	if err != nil {
		return nil, fmt.Errorf("axon binary not found: %w", err)
	}
	workDir := cwd
	if workDir == "" {
		workDir, _ = os.Getwd()
	}
	agent, _, err := acp.Start(ctx, workDir, bin, m.acpArgs(""), m.ExtraEnv, acp.Window{
		Info: acp.Info{Name: "axon-desktop", Title: "Axon Desktop"},
	})
	if err != nil {
		return nil, err
	}
	defer agent.Hangup()
	if !agent.Lists {
		return []acp.Session{}, nil
	}
	return agent.Sessions(ctx, cwd)
}

// Open starts a new ACP agent or dials a live local agent door, then opens a
// new session or reloads an existing session with its full history.
func (m *Manager) Open(ctx context.Context, req OpenRequest) (SessionState, error) {
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return SessionState{}, err
		}
	}
	connID := "c-" + strings.ToLower(rand.Text()[:8])
	mc := &managedConn{
		id:        connID,
		toolIndex: map[string]int{},
		asks:      map[string]chan string{},
		state: SessionState{
			ConnID:    connID,
			SessionID: req.SessionID,
			Cwd:       cwd,
			AgentYAML: strings.TrimSpace(req.AgentYAML),
			Messages:  []MessageView{},
			Pending:   []ACPQuestion{},
		},
	}

	win := acp.Window{
		Info: acp.Info{Name: "axon-desktop", Title: "Axon Desktop"},
		Update: func(_ string, u acp.Update) {
			mc.applyUpdate(u)
			m.emit(Event{Type: "snapshot", ConnID: connID, State: mc.snapshotPtr()})
		},
		Ask: func(askCtx context.Context, q acp.Question) string {
			return m.handleAsk(askCtx, mc, q)
		},
	}

	var (
		agent *acp.Agent
		pid   int
		err   error
	)

	// Try dialing a live local agent door first if PID was provided.
	if req.PID > 0 {
		if door, derr := acp.DoorPath(req.PID); derr == nil {
			if netConn, dialErr := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", door); dialErr == nil {
				if a, aerr := acp.Dial(ctx, netConn, win); aerr == nil {
					agent = a
					pid = req.PID
				} else {
					_ = netConn.Close()
				}
			}
		}
	}

	// Fall back to starting `axon -acp` (with optional `-agent <axon.yaml>`).
	if agent == nil {
		bin, berr := m.resolveBin()
		if berr != nil {
			return SessionState{}, fmt.Errorf("axon binary not found: %w", berr)
		}
		agent, pid, err = acp.Start(ctx, cwd, bin, m.acpArgs(mc.state.AgentYAML), m.ExtraEnv, win)
		if err != nil {
			return SessionState{}, err
		}
	}

	mc.agent = agent
	mc.state.PID = pid
	if agent.Info.Title != "" {
		mc.state.AgentName = agent.Info.Title
	} else if agent.Info.Name != "" {
		mc.state.AgentName = agent.Info.Name
	} else {
		mc.state.AgentName = "Axon Coder"
	}

	opened, err := agent.Open(ctx, acp.Open{
		SessionID: req.SessionID,
		Cwd:       cwd,
	})
	if err != nil {
		agent.Hangup()
		return SessionState{}, err
	}
	mc.mu.Lock()
	mc.state.SessionID = opened.SessionID
	snap := mc.snapshotLocked()
	mc.mu.Unlock()

	m.mu.Lock()
	m.conns[connID] = mc
	m.mu.Unlock()

	// Watch for process exit / hangup.
	go func() {
		<-agent.Gone()
		mc.mu.Lock()
		mc.state.Closed = true
		mc.state.Busy = false
		s := mc.snapshotLocked()
		mc.mu.Unlock()
		m.emit(Event{Type: "closed", ConnID: connID, State: &s})
	}()

	return snap, nil
}

// SendPrompt sends a user message to an open ACP session asynchronously.
func (m *Manager) SendPrompt(connID, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("prompt is empty")
	}
	mc, err := m.get(connID)
	if err != nil {
		return err
	}
	mc.mu.Lock()
	if mc.state.Closed {
		mc.mu.Unlock()
		return errors.New("session is closed")
	}
	if mc.state.Busy {
		mc.mu.Unlock()
		return errors.New("agent is already working")
	}
	mc.state.Busy = true
	mc.state.Error = ""
	mc.state.Messages = append(mc.state.Messages, MessageView{
		ID:   "m-" + strings.ToLower(rand.Text()[:6]),
		Role: "user",
		Text: text,
		At:   time.Now().Format("15:04:05"),
	})
	pctx, cancel := context.WithCancel(context.Background())
	mc.cancelRun = cancel
	sessionID := mc.state.SessionID
	snap := mc.snapshotLocked()
	mc.mu.Unlock()

	m.emit(Event{Type: "snapshot", ConnID: connID, State: &snap})

	go func() {
		defer cancel()
		done, perr := mc.agent.Prompt(pctx, acp.Prompt{
			SessionID: sessionID,
			Prompt:    []acp.Block{acp.Text(text)},
		})
		mc.mu.Lock()
		mc.state.Busy = false
		mc.cancelRun = nil
		if perr != nil {
			mc.state.Error = perr.Error()
		}
		s := mc.snapshotLocked()
		mc.mu.Unlock()

		if perr != nil {
			m.emit(Event{Type: "error", ConnID: connID, State: &s, Error: perr.Error()})
			return
		}
		m.emit(Event{Type: "done", ConnID: connID, State: &s, Reason: done.StopReason})
	}()
	return nil
}

// Cancel stops the currently running turn on connID.
func (m *Manager) Cancel(connID string) error {
	mc, err := m.get(connID)
	if err != nil {
		return err
	}
	mc.mu.Lock()
	cancel := mc.cancelRun
	sid := mc.state.SessionID
	agent := mc.agent
	mc.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if agent != nil && sid != "" {
		return agent.Cancel(sid)
	}
	return nil
}

// Close closes and cleans up an ACP connection.
func (m *Manager) Close(connID string) error {
	m.mu.Lock()
	mc, ok := m.conns[connID]
	if ok {
		delete(m.conns, connID)
	}
	m.mu.Unlock()
	if !ok {
		return nil
	}
	mc.mu.Lock()
	cancel := mc.cancelRun
	agent := mc.agent
	mc.state.Closed = true
	mc.state.Busy = false
	mc.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if agent != nil {
		agent.Hangup()
	}
	return nil
}

// CloseAll hangs up all active ACP connections.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.conns))
	for id := range m.conns {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.Close(id)
	}
}

// State returns the latest snapshot of connID.
func (m *Manager) State(connID string) (SessionState, error) {
	mc, err := m.get(connID)
	if err != nil {
		return SessionState{}, err
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.snapshotLocked(), nil
}

// ActiveCount returns the number of sessions currently executing a prompt.
func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, mc := range m.conns {
		mc.mu.Lock()
		if mc.state.Busy {
			n++
		}
		mc.mu.Unlock()
	}
	return n
}

// AnswerQuestion answers an in-band ACP permission question.
func (m *Manager) AnswerQuestion(connID, questionID, optionID string) error {
	mc, err := m.get(connID)
	if err != nil {
		return err
	}
	mc.mu.Lock()
	ch := mc.asks[questionID]
	mc.mu.Unlock()
	if ch == nil {
		return errors.New("question is no longer open")
	}
	select {
	case ch <- optionID:
	default:
	}
	return nil
}

func (m *Manager) handleAsk(ctx context.Context, mc *managedConn, q acp.Question) string {
	qid := q.ToolCall.ToolCallID
	if qid == "" {
		qid = "q-" + strings.ToLower(rand.Text()[:8])
	}
	aq := ACPQuestion{
		ConnID:     mc.id,
		QuestionID: qid,
		SessionID:  q.SessionID,
		Title:      q.ToolCall.Title,
		Input:      prettyJSON(q.ToolCall.RawInput),
		Options:    q.Options,
	}
	ch := make(chan string, 1)
	mc.mu.Lock()
	mc.asks[qid] = ch
	mc.state.Pending = append(mc.state.Pending, aq)
	snap := mc.snapshotLocked()
	mc.mu.Unlock()

	m.emit(Event{Type: "question", ConnID: mc.id, State: &snap, Question: &aq})

	defer func() {
		mc.mu.Lock()
		delete(mc.asks, qid)
		next := mc.state.Pending[:0]
		for _, p := range mc.state.Pending {
			if p.QuestionID != qid {
				next = append(next, p)
			}
		}
		mc.state.Pending = next
		s := mc.snapshotLocked()
		mc.mu.Unlock()
		m.emit(Event{Type: "snapshot", ConnID: mc.id, State: &s})
	}()

	select {
	case opt := <-ch:
		return opt
	case <-ctx.Done():
		return ""
	case <-time.After(2 * time.Minute):
		return ""
	}
}

func (mc *managedConn) applyUpdate(u acp.Update) {
	mc.mu.Lock()
	defer mc.mu.Unlock()

	switch u.Kind {
	case acp.UpdateUser:
		mc.appendTextLocked("user", u.Text())
	case acp.UpdateAgent:
		mc.appendTextLocked("agent", u.Text())
	case acp.UpdateThought:
		mc.appendTextLocked("thought", u.Text())
	case acp.UpdateTool, acp.UpdateToolNews:
		id := u.ToolCallID
		if id == "" {
			id = "t-" + strings.ToLower(rand.Text()[:6])
		}
		loc := ""
		if len(u.Locations) > 0 {
			loc = u.Locations[0].Path
		}
		if idx, ok := mc.toolIndex[id]; ok && idx < len(mc.state.Messages) && mc.state.Messages[idx].Tool != nil {
			tc := mc.state.Messages[idx].Tool
			if u.Title != "" {
				tc.Title = u.Title
			}
			if u.ToolKind != "" {
				tc.Kind = u.ToolKind
			}
			if u.Status != "" {
				tc.Status = u.Status
			}
			if len(u.RawInput) > 0 {
				tc.Input = prettyJSON(u.RawInput)
			}
			if len(u.RawOutput) > 0 {
				tc.Output = prettyJSON(u.RawOutput)
			}
			if loc != "" {
				tc.Location = loc
			}
		} else {
			tc := &ToolCallView{
				ID:       id,
				Title:    u.Title,
				Kind:     u.ToolKind,
				Status:   u.Status,
				Input:    prettyJSON(u.RawInput),
				Output:   prettyJSON(u.RawOutput),
				Location: loc,
			}
			if tc.Title == "" {
				tc.Title = "tool"
			}
			if tc.Status == "" {
				tc.Status = "in_progress"
			}
			mc.toolIndex[id] = len(mc.state.Messages)
			mc.state.Messages = append(mc.state.Messages, MessageView{
				ID:   id,
				Role: "tool",
				Tool: tc,
				At:   time.Now().Format("15:04:05"),
			})
		}
	case acp.UpdateUsage:
		if u.Used > 0 {
			mc.state.Tokens = u.Used
		}
		if u.Cost != nil && u.Cost.Amount > 0 {
			mc.state.CostUSD = u.Cost.Amount
		}
	}
}

func (mc *managedConn) appendTextLocked(role, text string) {
	if text == "" {
		return
	}
	if n := len(mc.state.Messages); n > 0 && mc.state.Messages[n-1].Role == role {
		mc.state.Messages[n-1].Text += text
		return
	}
	mc.state.Messages = append(mc.state.Messages, MessageView{
		ID:   "m-" + strings.ToLower(rand.Text()[:6]),
		Role: role,
		Text: text,
		At:   time.Now().Format("15:04:05"),
	})
}

func (mc *managedConn) snapshotPtr() *SessionState {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	s := mc.snapshotLocked()
	return &s
}

func (mc *managedConn) snapshotLocked() SessionState {
	s := mc.state
	s.Messages = make([]MessageView, len(mc.state.Messages))
	for i, msg := range mc.state.Messages {
		if msg.Tool != nil {
			tc := *msg.Tool
			msg.Tool = &tc
		}
		s.Messages[i] = msg
	}
	s.Pending = append([]ACPQuestion(nil), mc.state.Pending...)
	return s
}

func (m *Manager) get(connID string) (*managedConn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mc, ok := m.conns[connID]
	if !ok {
		return nil, fmt.Errorf("unknown session connection %q", connID)
	}
	return mc, nil
}

func (m *Manager) emit(ev Event) {
	if m.OnEvent != nil {
		m.OnEvent(ev)
	}
}

func prettyJSON(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "{}" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var v any
	if json.Unmarshal(raw, &v) == nil {
		if b, err := json.MarshalIndent(v, "", "  "); err == nil {
			return string(b)
		}
	}
	return trimmed
}
