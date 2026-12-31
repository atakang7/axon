package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/env/state"
)

// ProofHook automatically packages a post-turn WorkCard (git diff, live preview
// URL, Desktop+Mobile screenshots, test badge) whenever a runner finishes a turn
// without manually publishing a card.
type ProofHook func(ctx context.Context, st AgentState, prompt, assistantReply string) *WorkCard

// Manager is the stateful in-process implementation of ControlPlane.
// It owns every managed worker's lifecycle, FIFO/steer queue, live reconfig,
// atomic teardown, crash-safe persistence, and real-time event fan-out.
type Manager struct {
	machine   string
	factory   WorkerFactory
	store     *state.Store
	proofHook ProofHook
	peersFn   func(ctx context.Context) []PeerNode
	seq       atomic.Uint64

	mu            sync.RWMutex
	workers       map[string]*managedWorker
	cards         map[string]WorkCard
	focusedCardID string
	focusedPeer   *WorkCard // the focused card when another machine has it
	focusedAt     time.Time // zero after a restart
	cyclesRaw     json.RawMessage
	history       []FleetEvent

	// persistMu keeps snapshots in order: a slower, older one must never land
	// on disk after a newer one.
	persistMu sync.Mutex

	subMu sync.RWMutex
	subs  map[uint64]chan FleetEvent
	subID atomic.Uint64
}

// NewManager creates a ControlPlane Manager for machine using factory to boot
// each new worker.
func NewManager(machine string, factory WorkerFactory) *Manager {
	if machine == "" {
		machine, _ = os.Hostname()
		if machine == "" {
			machine = "local"
		}
	}
	return &Manager{
		machine: machine,
		factory: factory,
		workers: map[string]*managedWorker{},
		subs:    map[uint64]chan FleetEvent{},
	}
}

func (m *Manager) emit(ev FleetEvent) {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	if ev.Machine == "" {
		ev.Machine = m.machine
	}
	m.mu.Lock()
	m.history = append(m.history, ev)
	if len(m.history) > 600 {
		m.history = append([]FleetEvent(nil), m.history[len(m.history)-600:]...)
	}
	st := m.store
	m.mu.Unlock()
	if st != nil {
		_ = st.AppendEvent(ev)
	}
	m.subMu.RLock()
	for _, ch := range m.subs {
		select {
		case ch <- ev:
		default:
			// Never block the control plane on a slow subscriber.
		}
	}
	m.subMu.RUnlock()
}

// SetProofHook registers the automatic post-turn Proof Collector.
func (m *Manager) SetProofHook(fn ProofHook) {
	m.mu.Lock()
	m.proofHook = fn
	m.mu.Unlock()
}

// SetPeerDiscovery registers a function returning live peer nodes (local + Tailscale).
func (m *Manager) SetPeerDiscovery(fn func(ctx context.Context) []PeerNode) {
	m.mu.Lock()
	m.peersFn = fn
	m.mu.Unlock()
}

// Machine returns this manager's node name.
func (m *Manager) Machine() string { return m.machine }

// SetFocusedCard tracks which WorkCard the user currently has open/focused in UI
// so Voice commands like "approve this" or "make the title bigger" target it automatically.
func (m *Manager) SetFocusedCard(cardID string) {
	m.mu.Lock()
	m.focusedCardID = strings.TrimSpace(cardID)
	m.focusedPeer = nil
	m.focusedAt = time.Now()
	m.mu.Unlock()
	m.persist()
}

// FocusPeerCard focuses a card that lives on another machine. The card itself
// is kept, so asking what is focused never waits for that machine.
func (m *Manager) FocusPeerCard(ctx context.Context, machine, cardID string) error {
	cli, ok := m.ResolvePeerClient(ctx, machine)
	if !ok {
		return fmt.Errorf("control: unknown machine %q", machine)
	}
	cards, err := cli.ListCards(ctx, false)
	if err != nil {
		return err
	}
	for _, c := range cards {
		if c.ID == cardID {
			c.Machine = machine
			m.mu.Lock()
			m.focusedCardID, m.focusedPeer, m.focusedAt = "", &c, time.Now()
			m.mu.Unlock()
			return nil
		}
	}
	return fmt.Errorf("%w: %q on %s", ErrCardNotFound, cardID, machine)
}

// FocusedCard returns the currently focused WorkCard (if still present).
func (m *Manager) FocusedCard() (WorkCard, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.focusedPeer != nil {
		return *m.focusedPeer, true
	}
	if m.focusedCardID == "" {
		return WorkCard{}, false
	}
	c, ok := m.cards[m.focusedCardID]
	return c, ok
}

// FocusedAt is when the user opened the focused card, zero if that was before
// this daemon started.
func (m *Manager) FocusedAt() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.focusedAt
}

// Timeline returns recent FleetEvents (filtered to agentID when non-empty).
func (m *Manager) Timeline(agentID string, limit int) []FleetEvent {
	if limit <= 0 {
		limit = 100
	}
	id := strings.TrimSpace(agentID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []FleetEvent
	for i := len(m.history) - 1; i >= 0 && len(out) < limit; i-- {
		ev := m.history[i]
		if id == "" || strings.EqualFold(ev.AgentID, id) {
			out = append(out, ev)
		}
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out
}

// Subscribe returns a live channel of FleetEvents until ctx is cancelled.
func (m *Manager) Subscribe(ctx context.Context) (<-chan FleetEvent, error) {
	id := m.subID.Add(1)
	ch := make(chan FleetEvent, 64)
	m.subMu.Lock()
	m.subs[id] = ch
	m.subMu.Unlock()
	go func() {
		<-ctx.Done()
		m.subMu.Lock()
		delete(m.subs, id)
		close(ch)
		m.subMu.Unlock()
	}()
	return ch, nil
}

// List returns live snapshots of all active (non-stopped) managed workers.
func (m *Manager) List(_ context.Context) ([]AgentState, error) {
	m.mu.RLock()
	ws := make([]*managedWorker, 0, len(m.workers))
	for _, w := range m.workers {
		ws = append(ws, w)
	}
	m.mu.RUnlock()

	out := make([]AgentState, 0, len(ws))
	for _, w := range ws {
		w.mu.Lock()
		st := w.state
		st.QueueDepth = len(w.queue)
		w.mu.Unlock()
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out, nil
}

// Get returns the live AgentState for agentID (exact ID or name match).
func (m *Manager) Get(_ context.Context, agentID string) (AgentState, error) {
	w, err := m.resolve(agentID)
	if err != nil {
		return AgentState{}, err
	}
	w.mu.Lock()
	st := w.state
	st.QueueDepth = len(w.queue)
	w.mu.Unlock()
	return st, nil
}

func (m *Manager) resolve(agentID string) (*managedWorker, error) {
	id := strings.TrimSpace(agentID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	if w, ok := m.workers[id]; ok {
		return w, nil
	}
	lower := strings.ToLower(id)
	for _, w := range m.workers {
		w.mu.Lock()
		name := strings.ToLower(w.state.Name)
		pidStr := fmt.Sprintf("%d", w.state.PID)
		w.mu.Unlock()
		if name == lower || (pidStr != "0" && pidStr == id) {
			return w, nil
		}
	}
	return nil, fmt.Errorf("%w: %q", ErrNotFound, agentID)
}

// Spawn creates a brand-new managed worker with a unique SessionID, waits for
// the WorkerFactory to verify it is live, and starts its stateful loop.
func (m *Manager) Spawn(ctx context.Context, spec SpawnSpec) (AgentState, error) {
	if m.factory == nil {
		return AgentState{}, errors.New("control: no worker factory configured")
	}
	spec = spec.Normalize()
	n := m.seq.Add(1)
	now := time.Now()
	sessionID := strings.TrimSpace(spec.SessionID)
	if sessionID == "" {
		sessionID = fmt.Sprintf("worker-%d-%d", now.UnixNano(), n)
	}
	agentID := fmt.Sprintf("%s:w%d", m.machine, n)

	wctx, cancel := context.WithCancel(context.Background())
	handle, err := m.factory(ctx, spec, sessionID)
	if err != nil {
		cancel()
		return AgentState{}, fmt.Errorf("control: spawn failed: %w", err)
	}

	name := strings.TrimSpace(spec.Name)
	if name == "" {
		if spec.Project != "" {
			name = spec.Project
		} else if spec.Cwd != "" {
			name = filepath.Base(spec.Cwd)
		} else {
			name = fmt.Sprintf("worker-%d", n)
		}
	}
	project := spec.Project
	if project == "" && spec.Cwd != "" {
		project = filepath.Base(spec.Cwd)
	}

	st := AgentState{
		ID:           agentID,
		PID:          handle.PID(),
		Name:         name,
		Runner:       spec.Runner,
		Machine:      m.machine,
		SessionID:    sessionID,
		Project:      project,
		Cwd:          spec.Cwd,
		Role:         spec.Role,
		Model:        spec.Model,
		Mode:         spec.Mode,
		NoReasoning:  spec.NoReasoning,
		ContextLimit: spec.ContextLimit,
		Status:       StatusIdle,
		StartedAt:    now,
		UpdatedAt:    now,
	}

	w := &managedWorker{
		state:  st,
		handle: handle,
		ctx:    wctx,
		cancel: cancel,
		wake:   make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	if p := strings.TrimSpace(spec.InitialPrompt); p != "" {
		w.queue = append(w.queue, queuedPrompt{prompt: p})
		w.state.Status = StatusWorking
		w.state.QueueDepth = 1
		w.state.LastUserInput = clipText(p, 200)
	}

	m.mu.Lock()
	m.workers[agentID] = w
	m.mu.Unlock()
	m.persist()

	go m.runWorkerLoop(w) // starts with the queue, so an initial prompt needs no wake

	m.emit(FleetEvent{
		Kind:    EventAgentStarted,
		AgentID: agentID,
		Summary: fmt.Sprintf("spawned %s (session %s)", name, sessionID),
	})

	w.mu.Lock()
	snap := w.state
	snap.QueueDepth = len(w.queue)
	w.mu.Unlock()
	return snap, nil
}

// Send delivers a prompt to agentID in either ModeSteer (interrupt active turn
// and replace pending queue) or ModeQueue (append FIFO after current turn).
func (m *Manager) Send(ctx context.Context, agentID string, req SendRequest) (SendResult, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return SendResult{}, ErrEmptyPrompt
	}
	mode := req.Mode
	if mode == "" {
		mode = ModeSteer
	}
	w, err := m.resolve(agentID)
	if err != nil {
		return SendResult{}, err
	}
	if err := m.ensureHydrated(ctx, w); err != nil {
		return SendResult{}, err
	}

	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return SendResult{}, ErrAlreadyEnded
	}
	interrupted := false
	if mode == ModeSteer {
		// Replace any stale queued work and interrupt an active turn immediately.
		w.queue = []queuedPrompt{{prompt: prompt}}
		if w.state.Status == StatusWorking {
			w.state.Status = StatusInterrupting
			interrupted = true
		}
	} else {
		w.queue = append(w.queue, queuedPrompt{prompt: prompt})
	}
	depth := len(w.queue)
	id := w.state.ID
	w.mu.Unlock()

	if interrupted {
		w.interrupt()
	}
	w.signalWake()

	return SendResult{
		AgentID:     id,
		Mode:        mode,
		Interrupted: interrupted,
		QueueDepth:  depth,
	}, nil
}

// Interrupt cancels the active turn of agentID without stopping the worker.
func (m *Manager) Interrupt(_ context.Context, agentID string) error {
	w, err := m.resolve(agentID)
	if err != nil {
		return err
	}
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return ErrAlreadyEnded
	}
	w.queue = nil
	if w.state.Status == StatusWorking {
		w.state.Status = StatusInterrupting
	}
	w.mu.Unlock()
	w.interrupt()
	return nil
}

// Configure updates model, mode, reasoning, or context limit live mid-session.
func (m *Manager) Configure(_ context.Context, agentID string, patch ConfigPatch) (AgentState, error) {
	w, err := m.resolve(agentID)
	if err != nil {
		return AgentState{}, err
	}
	if patch.Model != nil {
		norm := NormalizeModel(*patch.Model)
		patch.Model = &norm
	}
	w.mu.Lock()
	hdl := w.handle
	w.mu.Unlock()
	if hdl != nil { // nil: restored from disk; the patch applies when it wakes
		if err := hdl.Configure(patch); err != nil {
			return AgentState{}, err
		}
	}
	w.mu.Lock()
	if patch.Model != nil {
		w.state.Model = *patch.Model
	}
	if patch.Mode != nil {
		w.state.Mode = *patch.Mode
	}
	if patch.NoReasoning != nil {
		w.state.NoReasoning = *patch.NoReasoning
	}
	if patch.ContextLimit != nil {
		w.state.ContextLimit = *patch.ContextLimit
	}
	w.state.UpdatedAt = time.Now()
	st := w.state
	w.mu.Unlock()
	m.persist()

	m.emit(FleetEvent{
		Kind:    EventConfigured,
		AgentID: st.ID,
		Summary: fmt.Sprintf("model=%q mode=%q no_reasoning=%v", st.Model, st.Mode, st.NoReasoning),
	})
	return st, nil
}

// Stop shuts down one worker or all workers (when agentID is "" or "all"),
// closes their handles/process groups, and removes them atomically.
func (m *Manager) Stop(_ context.Context, agentID string) error {
	id := strings.TrimSpace(agentID)
	var targets []*managedWorker

	m.mu.Lock()
	if id == "" || strings.EqualFold(id, "all") {
		for k, w := range m.workers {
			targets = append(targets, w)
			delete(m.workers, k)
		}
	} else {
		w, ok := m.workers[id]
		if !ok {
			// Also allow stopping by name or PID.
			lower := strings.ToLower(id)
			for k, cand := range m.workers {
				cand.mu.Lock()
				match := strings.ToLower(cand.state.Name) == lower || (cand.state.PID > 0 && fmt.Sprintf("%d", cand.state.PID) == id)
				cand.mu.Unlock()
				if match {
					w, ok = cand, true
					id = k
					break
				}
			}
		}
		if !ok {
			m.mu.Unlock()
			return fmt.Errorf("%w: %q", ErrNotFound, agentID)
		}
		targets = append(targets, w)
		delete(m.workers, id)
	}
	m.mu.Unlock()

	for _, w := range targets {
		w.mu.Lock()
		w.stopped = true
		w.queue = nil
		w.state.Status = StatusStopped
		w.state.UpdatedAt = time.Now()
		wid := w.state.ID
		hdl := w.handle
		cancel := w.cancel
		done := w.done
		w.mu.Unlock()

		if hdl != nil {
			hdl.Interrupt()
		}
		if cancel != nil {
			cancel()
		}
		if hdl != nil {
			_ = hdl.Close()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}
		m.emit(FleetEvent{Kind: EventAgentStopped, AgentID: wid, Summary: "stopped"})
	}
	m.persist()
	return nil
}
