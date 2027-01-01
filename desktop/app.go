package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/desktop/internal/chat"
	"github.com/atakang7/axon/v2/desktop/internal/conn"
	"github.com/atakang7/axon/v2/desktop/internal/notify"
	"github.com/atakang7/axon/v2/internal/fresh"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// FleetSnapshot is the full machine + agent + question + rule snapshot sent to the UI.
type FleetSnapshot struct {
	Machines  []conn.MachineView `json:"machines"`
	Hub       home.Joined        `json:"hub"`
	UpdatedAt string             `json:"updated_at"`
	Error     string             `json:"error,omitempty"`
}

// App is the Wails-bound backend controller for Axon Desktop.
// It holds no agent logic, model calls, or permission decisions.
type App struct {
	ctx     context.Context
	cancel  context.CancelFunc
	conn    *conn.Client
	connErr string
	chat    *chat.Manager

	mu       sync.Mutex
	streams  map[string]context.CancelFunc // machine addr -> relay SSE cancel
	notified map[string]bool               // question_id -> already notified
	lastSnap FleetSnapshot
}

// NewApp constructs the Axon Desktop backend controller.
func NewApp() *App {
	a := &App{
		streams:  map[string]context.CancelFunc{},
		notified: map[string]bool{},
	}
	c, err := conn.New()
	if err != nil {
		a.connErr = err.Error()
	} else {
		a.conn = c
	}
	a.chat = chat.NewManager("", a.onChatEvent)
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx, a.cancel = context.WithCancel(ctx)

	// Make way for a newer version only when no prompt is actively running.
	fresh.OnReplaced(func() bool {
		if a.chat.ActiveCount() > 0 {
			return false
		}
		wailsruntime.Quit(a.ctx)
		return true
	})

	go a.pollLoop()
}

func (a *App) shutdown(_ context.Context) {
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Lock()
	for addr, stop := range a.streams {
		stop()
		delete(a.streams, addr)
	}
	a.mu.Unlock()
	a.chat.CloseAll()
}

func (a *App) pollLoop() {
	a.RefreshFleet()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			a.RefreshFleet()
		}
	}
}

// RefreshFleet probes all discovered daemons, syncs live relay SSE streams,
// emits fleet:update to the UI, and returns the snapshot.
func (a *App) RefreshFleet() FleetSnapshot {
	snap := FleetSnapshot{
		Machines:  []conn.MachineView{},
		UpdatedAt: time.Now().Format("15:04:05"),
	}
	if a.conn == nil {
		snap.Error = a.connErr
		if snap.Error == "" {
			snap.Error = "desktop key not available"
		}
	} else {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
		defer cancel()
		snap.Machines = a.conn.Discover(ctx)
		snap.Hub = a.conn.Joined(ctx)
		a.syncStreams(snap.Machines)
	}
	a.mu.Lock()
	a.lastSnap = snap
	a.mu.Unlock()
	a.emit("fleet:update", snap)
	return snap
}

func (a *App) syncStreams(machines []conn.MachineView) {
	if a.conn == nil || a.ctx == nil {
		return
	}
	want := map[string]string{} // addr -> name
	for _, m := range machines {
		if m.Trusted && !m.Waiting && m.Online && !m.JoinRequired {
			want[m.Addr] = m.Name
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for addr, stop := range a.streams {
		if _, ok := want[addr]; !ok {
			stop()
			delete(a.streams, addr)
		}
	}
	for addr, name := range want {
		if _, ok := a.streams[addr]; ok {
			continue
		}
		sctx, stop := context.WithCancel(a.ctx)
		a.streams[addr] = stop
		go func(mAddr, mName string) {
			_ = a.conn.StreamEvents(sctx, mAddr, mName, func(u conn.RelayUpdate) {
				if u.Type == "question" && u.Question != nil {
					a.notifyQuestionOnce(u.Question)
				}
				a.emit("relay:update", u)
				go a.RefreshFleet()
			})
		}(addr, name)
	}
}

func (a *App) notifyQuestionOnce(q *conn.QuestionView) {
	a.mu.Lock()
	if a.notified[q.QuestionID] {
		a.mu.Unlock()
		return
	}
	a.notified[q.QuestionID] = true
	a.mu.Unlock()
	notify.Send("Approval needed — "+q.Where, q.Who+": "+q.What)
}

func (a *App) onChatEvent(ev chat.Event) {
	a.emit("chat:event", ev)
	switch ev.Type {
	case "done":
		name := "Axon Agent"
		if ev.State != nil && ev.State.AgentName != "" {
			name = ev.State.AgentName
		}
		notify.Send(name+" finished", "Turn completed ("+ev.Reason+")")
	case "question":
		if ev.Question != nil {
			notify.Send("Agent asks for approval", ev.Question.Title)
		}
	}
}

// GetVersion returns the desktop app build version string.
func (a *App) GetVersion() string {
	return versionLine()
}

// DefaultFolder returns the user's current or home directory for the new-agent picker.
func (a *App) DefaultFolder() string {
	if wd, err := os.Getwd(); err == nil && wd != "" {
		return wd
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return "."
}

// PickFolder opens the native OS directory picker.
func (a *App) PickFolder() (string, error) {
	if a.ctx == nil {
		return "", errors.New("window not ready")
	}
	return wailsruntime.OpenDirectoryDialog(a.ctx, wailsruntime.OpenDialogOptions{
		Title: "Choose project folder for Axon agent",
	})
}

// PickAgentYAML opens the native OS file picker for an axon.yaml manifest.
func (a *App) PickAgentYAML() (string, error) {
	if a.ctx == nil {
		return "", errors.New("window not ready")
	}
	return wailsruntime.OpenFileDialog(a.ctx, wailsruntime.OpenDialogOptions{
		Title: "Choose axon.yaml agent manifest",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "Axon Agent Manifest (*.yaml, *.yml)", Pattern: "*.yaml;*.yml"},
			{DisplayName: "All Files (*.*)", Pattern: "*.*"},
		},
	})
}

// ListSessions returns saved sessions from Terminal, VS Code, Mobile, or Desktop.
func (a *App) ListSessions(cwd string) ([]acp.Session, error) {
	ctx, cancel := context.WithTimeout(a.baseCtx(), 15*time.Second)
	defer cancel()
	return a.chat.ListSessions(ctx, cwd)
}

// OpenChat starts a new ACP agent, joins a live local agent by PID, or reopens a saved session.
func (a *App) OpenChat(req chat.OpenRequest) (chat.SessionState, error) {
	ctx, cancel := context.WithTimeout(a.baseCtx(), 25*time.Second)
	defer cancel()
	if req.Cwd != "" {
		req.Cwd = filepath.Clean(req.Cwd)
	}
	return a.chat.Open(ctx, req)
}

// SendPrompt sends a user prompt to an open ACP chat session.
func (a *App) SendPrompt(connID, text string) error {
	return a.chat.SendPrompt(connID, text)
}

// StopChat cancels the currently running turn on connID.
func (a *App) StopChat(connID string) error {
	return a.chat.Cancel(connID)
}

// CloseChat closes an ACP connection cleanly.
func (a *App) CloseChat(connID string) error {
	return a.chat.Close(connID)
}

// AnswerACPQuestion answers an in-band ACP permission prompt.
func (a *App) AnswerACPQuestion(connID, questionID, optionID string) error {
	return a.chat.AnswerQuestion(connID, questionID, optionID)
}

// AnswerQuestion answers a daemon relay permission question (allow_once, allow_always, reject_once).
func (a *App) AnswerQuestion(addr, questionID, optionID string) error {
	if a.conn == nil {
		return errors.New("desktop key not available")
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 10*time.Second)
	defer cancel()
	if err := a.conn.Answer(ctx, addr, questionID, optionID); err != nil {
		return err
	}
	go a.RefreshFleet()
	return nil
}

// SetRule updates a machine rule (free, ask, or never) on the daemon at addr.
func (a *App) SetRule(addr, door, who, rule string) (home.Member, error) {
	if a.conn == nil {
		return home.Member{}, errors.New("desktop key not available")
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 10*time.Second)
	defer cancel()
	m, err := a.conn.SetRule(ctx, addr, door, who, rule)
	if err == nil {
		go a.RefreshFleet()
	}
	return m, err
}

// RequestHubJoin asks the local Hub to let Desktop in. Somebody it trusts has to
// say yes.
func (a *App) RequestHubJoin() (home.Joined, error) {
	if a.conn == nil {
		return home.Joined{}, errors.New("desktop key not available")
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 10*time.Second)
	defer cancel()
	back, err := a.conn.Join(ctx)
	if err == nil {
		go a.RefreshFleet()
	}
	return back, err
}

func (a *App) baseCtx() context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func (a *App) emit(event string, payload any) {
	if a.ctx != nil {
		wailsruntime.EventsEmit(a.ctx, event, payload)
	}
}
