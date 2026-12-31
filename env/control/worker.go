package control

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

type queuedPrompt struct {
	prompt string
}

type managedWorker struct {
	mu      sync.Mutex
	state   AgentState
	handle  WorkerHandle
	ctx     context.Context
	cancel  context.CancelFunc
	endTurn context.CancelFunc // stops the turn under way; nil between turns
	wake    chan struct{}
	done    chan struct{}
	queue   []queuedPrompt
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
		w.mu.Lock()
		if w.stopped {
			w.mu.Unlock()
			return
		}
		if len(w.queue) == 0 {
			if w.state.Status != StatusIdle && w.state.Status != StatusError {
				w.state.Status = StatusIdle
				w.state.CurrentStep = ""
				w.state.CurrentTool = ""
				w.state.UpdatedAt = time.Now()
			}
			w.mu.Unlock()
			select {
			case <-w.ctx.Done():
				return
			case <-w.wake:
				continue
			}
		}
		next := w.queue[0]
		w.queue = w.queue[1:]
		w.state.Status = StatusWorking
		w.state.Turn++
		w.state.CurrentStep = "thinking"
		w.state.CurrentTool = ""
		w.state.LastUserInput = clipText(next.prompt, 200)
		w.state.LastError = ""
		w.state.UpdatedAt = time.Now()
		agentID := w.state.ID
		turnCtx, endTurn := context.WithCancel(w.ctx)
		w.endTurn = endTurn
		w.mu.Unlock()

		turnStartedAt := time.Now()
		m.emit(FleetEvent{
			Kind:    EventTurnStarted,
			AgentID: agentID,
			Summary: clipText(next.prompt, 120),
		})

		reply, err := w.handle.Step(turnCtx, next.prompt, func(toolName string) {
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
				m.emit(FleetEvent{Kind: EventToolStarted, AgentID: agentID, Summary: toolName})
			} else {
				m.emit(FleetEvent{Kind: EventToolFinished, AgentID: agentID})
			}
		})

		endTurn()

		w.mu.Lock()
		w.endTurn = nil
		wasStopped := w.stopped || w.ctx.Err() != nil
		if s, ok := w.handle.(SessionHandle); ok {
			if id := s.RunnerSessionID(); id != "" {
				w.state.SessionID = id // what a resume after a restart must pass
			}
		}
		w.state.CurrentTool = ""
		w.state.CurrentStep = ""
		w.state.UpdatedAt = time.Now()
		if wasStopped {
			w.state.Status = StatusStopped
			w.mu.Unlock()
			return
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				// Interrupted cleanly (either by Interrupt or by a steer Send).
				w.state.Status = StatusIdle
				w.mu.Unlock()
				continue
			}
			w.state.Status = StatusError
			w.state.LastError = err.Error()
			w.mu.Unlock()
			m.emit(FleetEvent{Kind: EventAgentError, AgentID: agentID, Summary: clipText(err.Error(), 200)})
			continue
		}
		w.state.LastSummary = clipText(reply, 240)
		w.state.LastReply = clipReply(reply)
		// Stay working until the proof is packaged: idle tells a waiting Cycle
		// that this turn's WorkCard is there to read.
		w.state.CurrentStep = "packaging proof"
		stSnap := w.state
		wctx := w.ctx
		w.mu.Unlock()
		m.persist()

		m.emit(FleetEvent{
			Kind:    EventTurnDone,
			AgentID: agentID,
			Summary: clipText(reply, 240),
		})

		// If the runner didn't publish a WorkCard manually during this turn, let
		// the platform ProofHook package a verified WorkBlock automatically.
		m.maybeCollectProof(wctx, stSnap, next.prompt, reply, turnStartedAt)
	}
}

func (m *Manager) maybeCollectProof(ctx context.Context, st AgentState, prompt, reply string, since time.Time) {
	m.mu.RLock()
	hook := m.proofHook
	alreadyPublished := false
	for _, c := range m.cards {
		if !c.CreatedAt.Before(since) && (strings.EqualFold(c.AgentID, st.ID) || (st.Name != "" && strings.EqualFold(c.AgentID, st.Name))) {
			alreadyPublished = true
			break
		}
	}
	m.mu.RUnlock()
	if hook == nil || alreadyPublished {
		return
	}
	if card := hook(ctx, st, prompt, reply); card != nil && strings.TrimSpace(card.Headline) != "" {
		if card.AgentID == "" {
			card.AgentID = st.ID
		}
		if card.Runner == "" {
			card.Runner = st.Runner
		}
		if card.Project == "" {
			card.Project = st.Project
		}
		if card.Cwd == "" {
			card.Cwd = st.Cwd
		}
		if card.Machine == "" {
			card.Machine = st.Machine
		}
		_, _ = m.PublishCard(ctx, *card)
	}
}

func (m *Manager) ensureHydrated(ctx context.Context, w *managedWorker) error {
	w.mu.Lock()
	if w.handle != nil || w.stopped {
		w.mu.Unlock()
		return nil
	}
	st := w.state
	w.mu.Unlock()

	if m.factory == nil {
		return errors.New("control: no worker factory configured to resume session")
	}
	spec := SpawnSpec{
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
