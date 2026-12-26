package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/letters"
	"github.com/atakang7/axon/v2/internal/state"
	"github.com/atakang7/axon/v2/internal/timers"
	"github.com/atakang7/axon/v2/internal/undo"
)

// ProofHook automatically packages a post-turn WorkCard (git diff, live preview
// URL, Desktop+Mobile screenshots, test badge) whenever a runner finishes a turn
// without manually publishing a card.
type ProofHook func(ctx context.Context, st AgentState, t Turn) *WorkCard

// Manager is the stateful in-process implementation of ControlPlane.
// It owns every managed worker's lifecycle, FIFO/steer queue, live reconfig,
// atomic teardown, crash-safe persistence, and real-time event fan-out.
type Manager struct {
	signInFirst time.Duration // see limit.go; tests do not wait that long
	machine     string
	born        time.Time
	factory     WorkerFactory
	store       *state.Store
	proofHook   ProofHook
	checked     func(context.Context, SpawnSpec) (AgentState, error)
	goOn        func(ctx context.Context, agentID, words string) (bool, error)
	working     func(agentID string) bool // whether its checked work is still under way
	timers      *timers.Store
	later       *later
	copies      *undo.Store
	workDir     func(AgentState) string
	peersFn     func(ctx context.Context) []PeerNode
	doesFn      func(machine string) []string // see PeerNode.Does
	known       func() string
	runners     func() []string
	named       func(said string) string
	record      record
	online      connection
	seq         atomic.Uint64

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
	unsaved   error // why the last snapshot is not on disk
	saving    bool  // saveLater is on it

	foldersMu sync.Mutex
	folders   map[string]*folder

	subMu sync.RWMutex
	subs  map[uint64]chan FleetEvent
	subID atomic.Uint64
}

type queuedPrompt struct {
	prompt    string
	continues bool
	about     string   // the work itself, when the prompt says more
	round     bool     // a step of checked work
	look      bool     // only a question
	tried     []string // who could not go on with it
	handed    bool     // it says so already
	on        string   // the result it is about
}

// queuedOnDisk is a queuedPrompt as it outlives a restart. Who failed at it
// before may do better by then.
type queuedOnDisk struct {
	Prompt    string `json:"prompt"`
	Continues bool   `json:"continues,omitempty"`
	About     string `json:"about,omitempty"`
	Round     bool   `json:"round,omitempty"`
	Look      bool   `json:"look,omitempty"`
}

// savedAgent is an agent on disk: with what it was told and has not begun.
type savedAgent struct {
	AgentState
	Queue []queuedOnDisk `json:"queue,omitempty"`
}

type managedWorker struct {
	mu      sync.Mutex
	state   AgentState
	handle  WorkerHandle
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}
	done    chan struct{}
	queue   []queuedPrompt
	stopped bool
	on      string             // the one result all unfinished work is about
	check   string             // the result that checked work goes on from
	from    string             // the copy of the folder from when it did
	since   time.Time          // when it did
	back    bool               // the turn is ended to take it back, so its end is no news
	endTurn context.CancelFunc // ends the running turn, if one runs
	known   string             // what this handle was told about the user
	waits   int                // counts the waits for a limit to end: only the last one is still on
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
		signInFirst: signInFirst,
		born:        time.Now(),
		machine:     machine,
		factory:     factory,
		workers:     map[string]*managedWorker{},
		subs:        map[uint64]chan FleetEvent{},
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

// Born is when this manager began.
func (m *Manager) Born() time.Time { return m.born }

// SetProofHook registers the automatic post-turn Proof Collector.
func (m *Manager) SetProofHook(fn ProofHook) {
	m.mu.Lock()
	m.proofHook = fn
	m.mu.Unlock()
}

// packing is the step of an agent whose work is done, but not told completely.
const packing = "packaging proof"

// SetChecked registers who runs work that is to be checked (SpawnSpec.Check).
// goOn hands the user's words to an agent whose checked work ended, so that what
// it changes then is checked too, and reports whether there was any. No words
// are a plain yes, which only means work that ended before it was right.
// working reports whether an agent's checked work is still under way.
func (m *Manager) SetChecked(fn func(context.Context, SpawnSpec) (AgentState, error), goOn func(ctx context.Context, agentID, words string) (bool, error), working func(agentID string) bool) {
	m.mu.Lock()
	m.checked, m.goOn, m.working = fn, goOn, working
	m.mu.Unlock()
}

// SetDoes registers what tells which jobs a machine does now.
func (m *Manager) SetDoes(fn func(machine string) []string) {
	m.mu.Lock()
	m.doesFn = fn
	m.mu.Unlock()
}

// SetPeerDiscovery registers a function returning live peer nodes (local + Tailscale).
func (m *Manager) SetPeerDiscovery(fn func(ctx context.Context) []PeerNode) {
	m.mu.Lock()
	m.peersFn = fn
	m.mu.Unlock()
}

// SetKnown registers what Axon knows about the user. Every agent, whatever runs
// it, is told with its first prompt and again when it changed.
func (m *Manager) SetKnown(fn func() string) {
	m.mu.Lock()
	m.known = fn
	m.mu.Unlock()
}

// toTell is what w has not been told about the user yet.
func (m *Manager) toTell(w *managedWorker) string {
	m.mu.RLock()
	fn := m.known
	m.mu.RUnlock()
	if fn == nil {
		return ""
	}
	now := fn()
	w.mu.Lock()
	defer w.mu.Unlock()
	if now == w.known {
		return ""
	}
	w.known = now
	if now == "" {
		return "[Forget what you were told about the user.]\n\n"
	}
	return now + "\n"
}

// Machine returns this manager's node name.
func (m *Manager) Machine() string { return m.machine }

// EnablePersistence attaches a crash-safe durable state.Store, reloading all
// saved WorkCards, sequence counters, focused card, and resumable AgentStates.
func (m *Manager) EnablePersistence(st *state.Store) error {
	if st == nil {
		return nil
	}
	snap, err := st.LoadSnapshot()
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.store = st
	if snap.Seq > m.seq.Load() {
		m.seq.Store(snap.Seq)
	}
	m.focusedCardID = snap.FocusedCardID
	m.cyclesRaw = snap.Cycles
	if len(snap.Cards) > 0 {
		var savedCards []WorkCard
		if json.Unmarshal(snap.Cards, &savedCards) == nil {
			if m.cards == nil {
				m.cards = map[string]WorkCard{}
			}
			for _, c := range savedCards {
				m.cards[c.ID] = c
			}
		}
	}
	if len(snap.Agents) > 0 {
		var savedAgents []savedAgent
		if json.Unmarshal(snap.Agents, &savedAgents) == nil {
			for _, a := range savedAgents {
				if a.Status == StatusStopped {
					continue
				}
				if a.Status == StatusWorking || a.Status == StatusStarting || a.Status == StatusInterrupting {
					a.Status = StatusIdle
				}
				a.CurrentStep = ""
				a.CurrentTool = ""
				a.QueueDepth = 0
				if a.Runner == "" {
					a.Runner = "axon"
				}
				var queue []queuedPrompt
				for _, q := range a.Queue {
					queue = append(queue, queuedPrompt{prompt: q.Prompt, continues: q.Continues, about: q.About, round: q.Round, look: q.Look})
				}
				// Rehydrated dormant worker: wakes and attaches handle on next Send/ReplyCard.
				m.workers[a.ID] = &managedWorker{
					state:   a.AgentState,
					queue:   queue,
					endTurn: func() {},
					wake:    make(chan struct{}, 1),
					done:    make(chan struct{}),
				}
			}
		}
	}
	for _, raw := range st.RecentEvents(300) {
		var ev FleetEvent
		if json.Unmarshal(raw, &ev) == nil && ev.Kind != "" {
			m.history = append(m.history, ev)
		}
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) persist() {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()
	m.mu.RLock()
	st := m.store
	if st == nil {
		m.mu.RUnlock()
		return
	}
	ws := make([]*managedWorker, 0, len(m.workers))
	for _, w := range m.workers {
		ws = append(ws, w)
	}
	cards := make([]WorkCard, 0, len(m.cards))
	for _, c := range m.cards {
		cards = append(cards, c)
	}
	focused := m.focusedCardID
	cyclesRaw := append(json.RawMessage(nil), m.cyclesRaw...)
	seq := m.seq.Load()
	m.mu.RUnlock()

	agents := make([]savedAgent, 0, len(ws))
	for _, w := range ws {
		w.mu.Lock()
		a := savedAgent{AgentState: w.state}
		for _, q := range w.queue {
			a.Queue = append(a.Queue, queuedOnDisk{q.prompt, q.continues, q.about, q.round, q.look})
		}
		w.mu.Unlock()
		agents = append(agents, a)
	}
	agentsJSON, _ := json.Marshal(agents)
	cardsJSON, _ := json.Marshal(cards)
	m.unsaved = st.SaveSnapshot(state.Snapshot{
		Seq:           seq,
		FocusedCardID: focused,
		Agents:        agentsJSON,
		Cards:         cardsJSON,
		Cycles:        cyclesRaw,
		UpdatedAt:     time.Now(),
	})
	if m.unsaved != nil && !m.saving {
		m.saving = true
		go m.saveLater()
	}
}

// saveAgain is how long to wait before trying to save once more: soon at
// first, as the trouble is mostly over in a moment.
var saveAgain = [2]time.Duration{2 * time.Second, 30 * time.Second}

// saveLater tries until it is saved. If it does not pass in a moment, it says
// so once: work that a restart would forget must not look safe.
func (m *Manager) saveLater() {
	for i := 0; ; i++ {
		time.Sleep(saveAgain[min(i, 1)])
		m.persist()
		m.persistMu.Lock()
		why := m.unsaved
		m.saving = why != nil
		m.persistMu.Unlock()
		if why == nil {
			return
		}
		if i == 0 {
			var file *fs.PathError
			if errors.As(why, &file) {
				why = file.Err
			}
			_, _ = m.PublishCard(context.Background(), WorkCard{Kind: CardError,
				Headline: fmt.Sprintf("I can't save on this computer: %v. The work goes on, but a restart would make me forget it.", why)})
		}
	}
}

// SaveCyclesBlob persists external Cycle Engine state inside the same atomic snapshot.
func (m *Manager) SaveCyclesBlob(raw json.RawMessage) {
	m.mu.Lock()
	m.cyclesRaw = append(json.RawMessage(nil), raw...)
	m.mu.Unlock()
	m.persist()
}

// LoadCyclesBlob returns any persisted Cycle Engine JSON snapshot.
func (m *Manager) LoadCyclesBlob() json.RawMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append(json.RawMessage(nil), m.cyclesRaw...)
}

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
func (m *Manager) List(ctx context.Context) ([]AgentState, error) {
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
	return append(append(out, m.laterStates()...), m.timerStates(ctx)...), nil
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
	said := letters.Lower(id)
	for _, w := range m.workers {
		w.mu.Lock()
		name := letters.Lower(w.state.Name)
		pidStr := fmt.Sprintf("%d", w.state.PID)
		w.mu.Unlock()
		if name == said || (pidStr != "0" && pidStr == id) {
			return w, nil
		}
	}
	return nil, fmt.Errorf("%w: %q", ErrNotFound, agentID)
}

// Spawn creates a brand-new managed worker with a unique SessionID, waits for
// the WorkerFactory to verify it is live, and starts its stateful loop.
func (m *Manager) Spawn(ctx context.Context, spec SpawnSpec) (AgentState, error) {
	if spec.Kind == KindTimer {
		return m.startTimer(ctx, spec)
	}
	if spec.Kind == KindLater {
		return m.startLater(spec)
	}
	if spec.Key != "" {
		if st, ok := m.started(spec.Key); ok {
			return st, nil
		}
	}
	if m.factory == nil {
		return AgentState{}, errors.New("control: no worker factory configured")
	}
	m.mu.RLock()
	named := m.named
	m.mu.RUnlock()
	if named != nil && NormalizeModel(spec.Runner) != "" {
		spec.Runner = named(spec.Runner)
	}
	asked := spec
	if spec.Why != "" { // chosen before the work was given to who checks it
		asked.Runner = ""
	}
	spec, _ = m.assign(spec, nil)
	spec = spec.Normalize()
	if spec.Look {
		spec.Check = nil // there will be no work to check
	}
	if spec.Check != nil {
		m.mu.RLock()
		checked := m.checked
		m.mu.RUnlock()
		if checked == nil {
			return AgentState{}, errors.New("control: nobody here can check work")
		}
		return checked(ctx, spec)
	}
	n := m.seq.Add(1)
	now := time.Now()
	sessionID := strings.TrimSpace(spec.SessionID)
	if sessionID == "" {
		sessionID = fmt.Sprintf("worker-%d-%d", now.UnixNano(), n)
	}
	agentID := fmt.Sprintf("%s:w%d", m.machine, n)

	wctx, cancel := context.WithCancel(context.Background())
	handle, err := m.factory(ctx, spec, sessionID)
	for not := map[string]bool{}; err != nil && !errors.Is(err, ErrNoFolder) && spec.Why != "" && ctx.Err() == nil; {
		m.record.add(Job{Agent: agentID, Runner: spec.Runner, Failed: clipText(err.Error(), 200), At: time.Now()})
		not[spec.Runner] = true
		next, ok := m.assign(asked, not)
		if !ok {
			break
		}
		spec = next.Normalize()
		spec.Check = nil
		handle, err = m.factory(ctx, spec, sessionID)
	}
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

	st := AgentState{
		ID:           agentID,
		PID:          handle.PID(),
		Name:         name,
		Runner:       spec.Runner,
		Machine:      m.machine,
		SessionID:    sessionID,
		Project:      projectOf(spec),
		Cwd:          spec.Cwd,
		Why:          spec.Why,
		Role:         spec.Role,
		For:          spec.For,
		Key:          spec.Key,
		Model:        spec.Model,
		Mode:         spec.Mode,
		NoReasoning:  spec.NoReasoning,
		ContextLimit: spec.ContextLimit,
		Status:       StatusIdle,
		StartedAt:    now,
		UpdatedAt:    now,
	}

	w := &managedWorker{
		state:   st,
		endTurn: func() {},
		handle:  handle,
		ctx:     wctx,
		cancel:  cancel,
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	if p := strings.TrimSpace(spec.InitialPrompt); p != "" {
		w.queue = append(w.queue, queuedPrompt{prompt: p, look: spec.Look})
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
	if _, ok := handle.(Looker); ok && spec.Look {
		return snap, nil
	}
	if who := m.waitsFor(snap); who != "" {
		snap.CurrentStep = "waiting for " + who + " to finish there"
	}
	return snap, nil
}

func (q queuedPrompt) task() string {
	if q.about != "" {
		return q.about
	}
	return q.prompt
}

func projectOf(spec SpawnSpec) string {
	if spec.Project == "" && spec.Cwd != "" {
		return filepath.Base(spec.Cwd)
	}
	return spec.Project
}

func (w *managedWorker) signalWake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) runWorkerLoop(w *managedWorker) {
	defer close(w.done)
	var leave func() // gives the folder back, while it is this worker's turn there
	rest := func() {
		if leave != nil {
			leave()
			leave = nil
		}
	}
	defer rest()
	for {
		w.mu.Lock()
		if w.stopped {
			w.mu.Unlock()
			return
		}
		if len(w.queue) == 0 {
			id, was := w.state.ID, w.state.Status
			if w.state.Status != StatusIdle && w.state.Status != StatusError {
				w.state.Status = StatusIdle
				w.state.CurrentStep = ""
				w.state.CurrentTool = ""
				w.state.UpdatedAt = time.Now()
			}
			w.mu.Unlock()
			rest()
			m.persist()
			if was != StatusIdle {
				m.emit(FleetEvent{Kind: EventAgentFree, AgentID: id})
			}
			select {
			case <-w.ctx.Done():
				return
			case <-w.wake:
				continue
			}
		}
		next := w.queue[0]
		w.queue = w.queue[1:]
		said := w.state.Note + next.prompt
		w.state.Note, w.state.Unfinished = "", said
		if w.state.Before != "" && w.on != next.on {
			w.on = "" // on top of other work that is not finished
		} else {
			w.on = next.on
		}
		if next.continues && !next.look && w.state.Before == "" {
			w.state.Before = w.state.LastBefore
		}
		w.state.Status = StatusWorking
		w.state.Turn++
		w.state.Halted = false
		w.state.Round, w.state.Look = next.round, next.look
		w.state.CurrentStep = "thinking"
		w.state.CurrentTool = ""
		w.state.LastUserInput = clipText(next.prompt, 200)
		w.state.LastError, w.state.Instead, w.state.GoesOn, w.state.SignIn = "", "", time.Time{}, ""
		w.state.UpdatedAt = time.Now()
		agentID, handle, runner := w.state.ID, w.handle, w.state.Runner
		ctx, cancel := context.WithCancel(w.ctx)
		w.endTurn = cancel // from here on a stop counts, also before the worker heard of the work
		w.mu.Unlock()

		looker, looks := handle.(Looker)
		if looks {
			looks = next.look
			looker.Look(looks)
		}
		var err error
		if leave == nil && !looks {
			leave, err = m.takeTurn(ctx, w)
		}
		turnStartedAt, from := time.Now(), m.seq.Add(1)
		m.emit(FleetEvent{
			Kind:    EventTurnStarted,
			AgentID: agentID,
			Summary: clipText(next.prompt, 120),
		})

		var reply string
		var waited time.Duration
		if err == nil {
			ask := said
			if next.look {
				ask += justLook
			}
			if !looks { // one that can't promise it is watched like at any work
				m.keepBefore(w)
			}
			m.persist() // should the power go now, what it was doing is known
			reply, waited, err = m.step(ctx, w, runner, handle, m.toTell(w)+ask, func(toolName string) {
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
		}

		w.mu.Lock()
		if err != nil && ctx.Err() != nil {
			err = context.Canceled
		}
		cancel()
		if err != nil {
			w.known = "" // it may never have read it: say it again next time
		}
		wasStopped := w.stopped || w.ctx.Err() != nil
		if s, ok := w.handle.(SessionHandle); ok {
			if id := s.RunnerSessionID(); id != "" {
				w.state.SessionID = id // what a resume after a restart must pass
			}
		}
		w.state.CurrentTool = ""
		w.state.CurrentStep = ""
		w.state.Unfinished = ""
		w.state.UpdatedAt = time.Now()
		if wasStopped {
			w.state.Status = StatusStopped
			w.mu.Unlock()
			m.tellHalfway(w)
			return
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				// Interrupted cleanly (either by Interrupt or by a steer Send).
				w.state.Status = StatusIdle
				silent := len(w.queue) > 0 || w.back
				w.mu.Unlock()
				if !silent && !looks {
					m.tellHalfway(w)
				}
				continue
			}
			stSnap := w.state
			w.mu.Unlock()
			m.did(stSnap, handle, next.task(), time.Since(turnStartedAt)-waited, err)
			if m.handOver(w, next, err) {
				continue
			}
			instead := m.whoElse(stSnap, next)
			w.mu.Lock()
			w.state.Status = StatusError
			w.state.LastError, w.state.Instead = err.Error(), instead
			w.state.GoesOn = limitEnds(err.Error(), time.Now())
			if (errors.Is(err, ErrSignedOut) || w.state.GoesOn.IsZero() && swamped.MatchString(err.Error())) && stSnap.Runner != "" {
				w.state.GoesOn, w.state.SignIn = time.Now().Round(0).Add(signInAgain), stSnap.Runner
			}
			goesOn, signIn := w.state.GoesOn, w.state.SignIn
			if len(w.queue) > 0 {
				goesOn, w.state.GoesOn, w.state.SignIn = time.Time{}, time.Time{}, "" // it has more to do now
			}
			if !next.round {
				w.state.Note = fmt.Sprintf("[This could not be finished: %s. See what is there already before you go on with it.]\n%s\n\n[The user now says:]\n",
					clipText(err.Error(), 200), said)
			}
			w.mu.Unlock()
			m.emit(FleetEvent{Kind: EventAgentError, AgentID: agentID, Summary: clipText(err.Error(), 200)})
			if !goesOn.IsZero() && stSnap.For == "" { // whoever has work checked waits for the check
				_ = m.GoOnAt(agentID, goesOn, signIn)
			}
			if !next.round && stSnap.For == "" {
				m.tellFailed(w, err)
			}
			continue
		}
		w.state.LastSummary = clipText(reply, 240)
		w.state.LastReply = clipReply(reply)
		// Stay working until the proof is packaged: idle tells a waiting Cycle
		// that this turn's WorkCard is there to read.
		w.state.CurrentStep = packing
		stSnap := w.state
		if looks {
			stSnap.Before = "" // its last work can still go on, or be taken back
		} else {
			w.state.LastBefore, w.state.Before = w.state.Before, ""
		}
		wctx := w.ctx
		w.mu.Unlock()
		if !looks { // an answer says little about how good or quick its work is
			m.did(stSnap, handle, next.task(), time.Since(turnStartedAt)-waited, nil)
		}
		m.persist()

		m.emit(FleetEvent{
			Kind:    EventTurnDone,
			AgentID: agentID,
			Summary: clipText(reply, 240),
		})

		// If the runner didn't publish a WorkCard manually during this turn, let
		// the platform ProofHook package a verified WorkBlock automatically.
		m.maybeCollectProof(wctx, w, stSnap, Turn{Prompt: next.prompt, Reply: reply, Look: next.look, Known: looks}, from)
	}
}

func (m *Manager) maybeCollectProof(ctx context.Context, w *managedWorker, st AgentState, t Turn, from uint64) {
	after := m.seeChanges(ctx, st, &t)
	t.Look = t.Look && t.Known && len(t.Files) == 0 // one that changed something did work
	before := st.Before
	if after == "" {
		before = ""
	}
	m.mu.Lock()
	hook := m.proofHook
	alreadyPublished := false
	for id, c := range m.cards {
		if c.nth > from && (strings.EqualFold(c.AgentID, st.ID) || (st.Name != "" && strings.EqualFold(c.AgentID, st.Name))) {
			alreadyPublished = true
			c.Before, c.After = before, after // it can be undone like any other
			m.cards[id] = c
		}
	}
	m.mu.Unlock()
	if hook == nil || alreadyPublished {
		return
	}
	hurry, seen := make(chan struct{}), make(chan struct{})
	defer close(seen)
	go func() {
		for {
			select {
			case <-seen:
				return
			case <-time.After(200 * time.Millisecond):
			}
			w.mu.Lock()
			waiting := len(w.queue) > 0
			w.mu.Unlock()
			if waiting {
				close(hurry)
				return
			}
		}
	}()
	t.Hurry = hurry
	if card := hook(ctx, st, t); card != nil && strings.TrimSpace(card.Headline) != "" {
		card.Before, card.After = before, after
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
	w.handle, w.known = handle, ""
	w.ctx = wctx
	w.cancel = cancel
	w.done = make(chan struct{})
	w.state.PID = handle.PID()
	w.mu.Unlock()

	go m.runWorkerLoop(w)
	return nil
}

// Send delivers a prompt to agentID in either ModeSteer (interrupt active turn
// and replace pending queue) or ModeQueue (append FIFO after current turn).
// What is said to an agent whose work is checked becomes part of that work.
// justLook goes with a question.
const justLook = "\n\n[This is only a question. Look at what you need and answer in a few plain sentences. You can't change anything now, so don't try.]"

func (m *Manager) Send(ctx context.Context, agentID string, req SendRequest) (SendResult, error) {
	if m.heard(agentID, req.Key) {
		return SendResult{AgentID: agentID, Mode: ModeQueue}, nil
	}
	if req.Look {
		return m.ask(ctx, agentID, req)
	}
	prompt := strings.TrimSpace(req.Prompt)
	m.mu.RLock()
	goOn := m.goOn
	m.mu.RUnlock()
	if goOn != nil && !req.Round && prompt != "" {
		words := prompt
		if PlainYes(prompt) {
			words = ""
		}
		if w, err := m.resolve(agentID); err == nil {
			w.mu.Lock()
			agentID = w.state.ID
			w.mu.Unlock()
			if words == "" {
				if err := m.useOther(ctx, w); err != nil {
					return SendResult{}, err
				}
			}
		}
		m.goesOnFrom(ctx, agentID, "")
		if took, err := goOn(ctx, agentID, words); took || err != nil {
			return SendResult{AgentID: agentID, Mode: ModeSteer}, err
		}
	}
	return m.send(ctx, agentID, req)
}

// ask puts a question to an agent. One that is busy, or in the middle of
// checked work, is left alone: somebody else looks and answers.
func (m *Manager) ask(ctx context.Context, agentID string, req SendRequest) (SendResult, error) {
	w, err := m.resolve(agentID)
	if err != nil {
		return m.send(ctx, agentID, req)
	}
	w.mu.Lock()
	st := w.state
	busy := !w.stopped && (st.Status == StatusWorking || st.Status == StatusInterrupting || len(w.queue) > 0 || !st.GoesOn.IsZero())
	w.mu.Unlock()
	m.mu.RLock()
	working := m.working
	m.mu.RUnlock()
	if !busy && (working == nil || !working(jobOf(st))) {
		return m.send(ctx, st.ID, req)
	}
	aside, err := m.Spawn(ctx, SpawnSpec{Name: st.Name + " question", Project: st.Project, Cwd: st.Cwd,
		NoReasoning: st.NoReasoning, Look: true, InitialPrompt: req.Prompt})
	return SendResult{AgentID: aside.ID, Mode: ModeQueue}, err
}

func (m *Manager) send(ctx context.Context, agentID string, req SendRequest) (SendResult, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return SendResult{}, ErrEmptyPrompt
	}
	mode := req.Mode
	if mode == "" {
		mode = ModeSteer
	}
	if added, err := m.addLater(agentID, prompt); added || err != nil {
		return SendResult{AgentID: agentID, Mode: ModeQueue}, err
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
	said := queuedPrompt{prompt: prompt, continues: req.Continues, about: req.About, round: req.Round, look: req.Look, on: req.on}
	interrupted := false
	if mode == ModeSteer {
		// Replace any stale queued work and interrupt an active turn immediately.
		w.queue = []queuedPrompt{said}
		if w.state.Status == StatusWorking {
			w.state.Status = StatusInterrupting
			interrupted = true
		}
	} else {
		w.queue = append(w.queue, said)
	}
	depth := len(w.queue)
	id := w.state.ID
	if interrupted {
		w.endTurn()
	}
	w.mu.Unlock()
	if req.Wrong {
		m.record.judge(id, time.Now(), false)
	}

	w.signalWake()
	m.persist() // whoever was told that it was heard can count on it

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
	w.state.Halted = true
	if w.state.Status == StatusWorking {
		w.state.Status = StatusInterrupting
		w.endTurn()
	}
	w.mu.Unlock()
	return nil
}

// Configure updates model, mode, reasoning, or context limit live mid-session.
func (m *Manager) Configure(ctx context.Context, agentID string, patch ConfigPatch) (AgentState, error) {
	if patch.Seconds != nil {
		return m.move(ctx, agentID, time.Duration(min(max(*patch.Seconds, 0), 1<<30))*time.Second)
	}
	if patch.Model != nil {
		norm := NormalizeModel(*patch.Model)
		patch.Model = &norm
	}
	w, err := m.resolve(agentID)
	if err != nil {
		if st, ok, lerr := m.configureLater(agentID, patch); ok || lerr != nil {
			return st, lerr
		}
		return AgentState{}, err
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
func (m *Manager) Stop(ctx context.Context, agentID string) error {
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
			said := letters.Lower(id)
			for k, cand := range m.workers {
				cand.mu.Lock()
				match := letters.Lower(cand.state.Name) == said || (cand.state.PID > 0 && fmt.Sprintf("%d", cand.state.PID) == id)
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
			if was, err := m.dropLater(id); was || err != nil {
				return err
			}
			if was, err := m.stopTimer(ctx, id); was || err != nil {
				return err
			}
			return fmt.Errorf("%w: %q", ErrNotFound, agentID)
		}
		targets = append(targets, w)
		delete(m.workers, id)
	}
	m.mu.Unlock()
	if id == "" || strings.EqualFold(id, "all") {
		if _, err := m.dropLater("all"); err != nil {
			return err
		}
	}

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

// heard is whether an agent already has the words with that key. From now on it
// has.
func (m *Manager) heard(agentID, key string) bool {
	w, err := m.resolve(agentID)
	if err != nil || key == "" {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	was := w.state.Heard
	w.state.Heard = key
	return was == key
}
