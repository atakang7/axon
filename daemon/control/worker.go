package control

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
)

type queuedPrompt struct {
	prompt string
	tries  int // turns begun with it, also by a daemon that ended since
}

// maxTries ends a prompt that takes the daemon down each time.
const maxTries = 3

// words is what the agent is told. One that was cut off may have done a part.
func (q queuedPrompt) words() string {
	if q.tries <= 1 {
		return q.prompt
	}
	return "The machine was interrupted while you were on this. Look at what is done already, then finish it:\n\n" + q.prompt
}

type managedWorker struct {
	mu      sync.Mutex
	state   home.AgentState
	handle  WorkerHandle
	ctx     context.Context
	cancel  context.CancelFunc
	endTurn context.CancelFunc // stops the turn under way; nil between turns
	wake    chan struct{}
	done    chan struct{}
	queue   []queuedPrompt
	now     *queuedPrompt // what the turn under way is about
	stopped bool
}

// interrupt stops the turn under way. The handle may not have begun it yet and
// so have nothing to stop; the turn's context covers that.
func (w *managedWorker) interrupt() {
	w.mu.Lock()
	hdl, endTurn := w.handle, w.endTurn
	w.mu.Unlock()
	if hdl != nil { // nil: restored from disk and not woken yet
		hdl.Interrupt()
	}
	if endTurn != nil {
		endTurn()
	}
}

func (w *managedWorker) signalWake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) runWorkerLoop(w *managedWorker) {
	defer close(w.done)
	for {
		next, turnCtx, ok := w.nextTurn()
		if !ok {
			return
		}
		m.persist() // that it began, before anything happens
		m.runTurn(w, turnCtx, next.words())
	}
}

// nextTurn waits for a queued prompt and marks the worker working on it.
// ok is false once the worker is stopped.
func (w *managedWorker) nextTurn() (next queuedPrompt, turnCtx context.Context, ok bool) {
	for {
		w.mu.Lock()
		if w.stopped {
			w.mu.Unlock()
			return next, nil, false
		}
		if len(w.queue) > 0 {
			break
		}
		if w.state.Status != home.StatusIdle && w.state.Status != home.StatusError {
			w.state.Status = home.StatusIdle
			w.state.CurrentStep = ""
			w.state.CurrentTool = ""
			w.state.UpdatedAt = time.Now()
		}
		w.mu.Unlock()
		select {
		case <-w.ctx.Done():
			return next, nil, false
		case <-w.wake:
		}
	}
	defer w.mu.Unlock()
	next = w.queue[0]
	w.queue = w.queue[1:]
	next.tries++
	w.now = &next
	w.state.Status = home.StatusWorking
	w.state.Turn++
	w.state.CurrentStep = "thinking"
	w.state.CurrentTool = ""
	w.state.LastUserInput = clipText(next.prompt, 200)
	w.state.LastError = ""
	w.state.UpdatedAt = time.Now()
	turnCtx, w.endTurn = context.WithCancel(w.ctx)
	return next, turnCtx, true
}

func (m *Manager) runTurn(w *managedWorker, ctx context.Context, prompt string) {
	agentID, _ := w.identity()
	m.emit(home.FleetEvent{Kind: home.EventTurnStarted, AgentID: agentID, Summary: clipText(prompt, 120)})

	reply, err := w.handle.Step(ctx, prompt, func(toolName string) { m.reportTool(w, agentID, toolName) })

	state, done := w.endTurnWith(reply, err)
	if !done {
		m.persist()
		if state.Status == home.StatusError {
			m.emit(home.FleetEvent{Kind: home.EventAgentError, AgentID: agentID, Summary: clipText(err.Error(), 200)})
		}
		return
	}
	m.persist()
	m.emit(home.FleetEvent{Kind: home.EventTurnDone, AgentID: agentID, Summary: clipText(reply, 240), Detail: state.Name})
}

// Announce broadcasts a timer or daemon notice to all ACP event subscribers.
func (m *Manager) Announce(summary string) {
	if strings.TrimSpace(summary) == "" {
		return
	}
	m.emit(home.FleetEvent{Kind: home.EventTimerDone, Summary: summary})
}

func (w *managedWorker) identity() (agentID string, workerCtx context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state.ID, w.ctx
}

// reportTool shows the tool a turn is running; an empty name means it finished.
func (m *Manager) reportTool(w *managedWorker, agentID, toolName string) {
	w.mu.Lock()
	w.state.CurrentTool = toolName
	if toolName != "" {
		w.state.CurrentStep = "running " + toolName
	} else {
		w.state.CurrentStep = "thinking"
	}
	w.state.UpdatedAt = time.Now()
	w.mu.Unlock()
	if toolName != "" {
		m.emit(home.FleetEvent{Kind: home.EventToolStarted, AgentID: agentID, Summary: toolName})
	} else {
		m.emit(home.FleetEvent{Kind: home.EventToolFinished, AgentID: agentID})
	}
}

// endTurnWith records how the turn ended and returns a snapshot of the state.
// done is true when it produced a reply; otherwise it was stopped,
// interrupted, or failed.
func (w *managedWorker) endTurnWith(reply string, err error) (state home.AgentState, done bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.endTurn()
	w.endTurn = nil
	w.now = nil
	if s, ok := w.handle.(SessionHandle); ok {
		if id := s.RunnerSessionID(); id != "" {
			w.state.SessionID = id // what a resume after a restart must pass
		}
	}
	w.state.CurrentTool = ""
	w.state.CurrentStep = ""
	w.state.UpdatedAt = time.Now()
	switch {
	case w.stopped || w.ctx.Err() != nil:
		w.state.Status = home.StatusStopped
	case errors.Is(err, context.Canceled):
		// Interrupted cleanly (either by Interrupt or by a steer Send).
		w.state.Status = home.StatusIdle
	case err != nil:
		w.state.Status = home.StatusError
		w.state.LastError = err.Error()
	default:
		w.state.LastSummary = clipText(reply, 240)
		w.state.LastReply = clipReply(reply)
		w.state.Status = home.StatusIdle
		done = true
	}
	return w.state, done
}

func (m *Manager) ensureHydrated(ctx context.Context, w *managedWorker) error {
	w.mu.Lock()
	if mortal, ok := w.handle.(MortalHandle); ok && mortal.Gone() && !w.stopped {
		dead, end, done := w.handle, w.cancel, w.done
		w.mu.Unlock()
		end()
		<-done
		_ = dead.Close()
		w.mu.Lock()
		if w.handle == dead {
			w.handle = nil
		}
	}
	if w.handle != nil || w.stopped {
		w.mu.Unlock()
		return nil
	}
	st := w.state
	w.mu.Unlock()

	if m.factory == nil {
		return errors.New("control: no worker factory configured to resume session")
	}
	spec := home.SpawnSpec{
		Name:         st.Name,
		Runner:       st.Runner,
		Machine:      st.Machine,
		SessionID:    st.SessionID,
		Cwd:          st.Cwd,
		Project:      st.Project,
		Role:         st.Role,
		Model:        st.Model,
		Mode:         st.Mode,
		NoReasoning:  st.NoReasoning,
		ContextLimit: st.ContextLimit,
	}.Normalize()

	handle, err := m.factory(ctx, spec, st.SessionID)
	if err != nil {
		return fmt.Errorf("control: resume %s failed: %w", st.ID, err)
	}
	wctx, cancel := context.WithCancel(context.Background())

	w.mu.Lock()
	if w.handle != nil {
		w.mu.Unlock()
		cancel()
		_ = handle.Close()
		return nil
	}
	w.handle = handle
	w.ctx = wctx
	w.cancel = cancel
	w.done = make(chan struct{})
	w.state.PID = handle.PID()
	w.mu.Unlock()

	go m.runWorkerLoop(w)
	return nil
}

// maxReply bounds the answer kept per agent; a verifier's fix list fits easily.
const maxReply = 16000

// clipReply keeps the answer's own lines, dropping only what is past maxReply.
func clipReply(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxReply {
		return s
	}
	return strings.ToValidUTF8(s[:maxReply], "") + "…"
}

func clipText(s string, maxLen int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if len(s) <= maxLen {
		return s
	}
	return strings.ToValidUTF8(s[:maxLen], "") + "…"
}
