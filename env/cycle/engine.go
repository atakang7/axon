// Package cycle implements Axon's stateful Multi-Agent Cycle Engine ("Apple
// Shortcuts for Engineering Loops"). A Cycle pairs any Builder runner (e.g.
// Claude Code on `lab` or Codex locally) with any Verifier runner (e.g. Axon
// with browser/screenshot QA), automatically handing the Builder's Proof Block
// (git diff, live preview URL, screenshots) to the Verifier and iterating up
// to MaxRounds (default 3) until VERDICT: PASS or human review.
package cycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/env/control"
)

// Status tracks the lifecycle of a multi-agent Cycle.
type Status string

const (
	StatusRunning    Status = "running"
	StatusPassed     Status = "passed"
	StatusNeedsHuman Status = "needs_human"
	StatusStopped    Status = "stopped"
	StatusError      Status = "error"
)

// StageRunner configures one participant (Builder or Verifier) in a Cycle.
type StageRunner struct {
	Runner  string `json:"runner"`            // "axon", "claude", "codex", "antigravity"
	Machine string `json:"machine,omitempty"` // e.g. "zperson", "lab" ("" = local)
	Model   string `json:"model,omitempty"`
	Role    string `json:"role,omitempty"`
}

// Spec defines a new multi-agent Cycle to launch.
type Spec struct {
	Name      string      `json:"name,omitempty"`
	Project   string      `json:"project,omitempty"`
	Cwd       string      `json:"cwd,omitempty"`
	Goal      string      `json:"goal"`
	Builder   StageRunner `json:"builder"`
	Verifier  StageRunner `json:"verifier"`
	MaxRounds int         `json:"max_rounds,omitempty"` // default 3, max 8
}

// RoundLog records one Builder -> Verifier iteration inside a Cycle.
type RoundLog struct {
	Round           int       `json:"round"`
	BuilderSummary  string    `json:"builder_summary,omitempty"`
	CardID          string    `json:"card_id,omitempty"`
	VerifierVerdict string    `json:"verifier_verdict,omitempty"` // "PASS" or "REVISE"
	VerifierNotes   string    `json:"verifier_notes,omitempty"`
	CompletedAt     time.Time `json:"completed_at"`
}

// State is the durable, UI/Voice-inspectable state of one Cycle.
type State struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	Project         string      `json:"project,omitempty"`
	Cwd             string      `json:"cwd,omitempty"`
	Goal            string      `json:"goal"`
	Builder         StageRunner `json:"builder"`
	Verifier        StageRunner `json:"verifier"`
	BuilderAgentID  string      `json:"builder_agent_id,omitempty"`
	VerifierAgentID string      `json:"verifier_agent_id,omitempty"`
	CurrentRound    int         `json:"current_round"`
	MaxRounds       int         `json:"max_rounds"`
	Phase           string      `json:"phase,omitempty"` // "building", "verifying", "done"
	Status          Status      `json:"status"`
	FinalCardID     string      `json:"final_card_id,omitempty"`
	LastError       string      `json:"last_error,omitempty"`
	Rounds          []RoundLog  `json:"rounds,omitempty"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

// RoleVerifier marks a Cycle's verifier. It judges the builder's proof and
// needs none of its own.
const RoleVerifier = "verifier"

// PlaneResolver resolves a machine name ("local", "lab") to its ControlPlane,
// or nil when no such machine answers. An empty name never reaches it.
type PlaneResolver func(ctx context.Context, machine string) control.ControlPlane

// BlobPersistence hooks Cycle state into internal/control's atomic state.json.
type BlobPersistence interface {
	SaveCyclesBlob(raw json.RawMessage)
	LoadCyclesBlob() json.RawMessage
}

// Engine manages active and historical multi-agent Cycles.
type Engine struct {
	local   control.ControlPlane
	resolve PlaneResolver
	persist BlobPersistence
	seq     atomic.Uint64

	// saveMu keeps saves in order, and hides an outcome from List until it is
	// on disk: a restart never takes back what a reader was told.
	saveMu  sync.RWMutex
	mu      sync.RWMutex
	cycles  map[string]*managedCycle
	pollDur time.Duration
}

type managedCycle struct {
	mu     sync.Mutex
	state  State
	cancel context.CancelFunc
}

// NewEngine creates a Cycle Engine backed by local ControlPlane and optional
// peer resolver + durable blob persistence.
func NewEngine(local control.ControlPlane, resolve PlaneResolver, persist BlobPersistence) *Engine {
	e := &Engine{
		local:   local,
		resolve: resolve,
		persist: persist,
		cycles:  map[string]*managedCycle{},
		pollDur: 40 * time.Millisecond,
	}
	if persist != nil {
		if raw := persist.LoadCyclesBlob(); len(raw) > 0 {
			var saved []State
			if json.Unmarshal(raw, &saved) == nil {
				var maxSeq uint64
				for _, st := range saved {
					if st.Status == StatusRunning {
						st.Status = StatusStopped
						st.Phase = "interrupted_by_restart"
					}
					e.cycles[st.ID] = &managedCycle{state: st}
					var n uint64
					if _, err := fmt.Sscanf(st.ID, "cycle-%d", &n); err == nil && n > maxSeq {
						maxSeq = n
					}
				}
				e.seq.Store(maxSeq)
			}
		}
	}
	return e
}

// plane is the ControlPlane for machine, or nil when no such machine answers:
// work meant for another machine never runs here instead.
func (e *Engine) plane(ctx context.Context, machine string) control.ControlPlane {
	if e.resolve != nil && strings.TrimSpace(machine) != "" {
		return e.resolve(ctx, machine)
	}
	return e.local
}

// Running reports how many Cycles are in progress.
func (e *Engine) Running() int {
	n := 0
	for _, st := range e.List() {
		if st.Status == StatusRunning {
			n++
		}
	}
	return n
}

// Owns reports whether agentID is working inside a running Cycle. Its rounds
// are the Cycle's own business: the user hears the outcome.
func (e *Engine) Owns(agentID string) bool {
	for _, st := range e.List() {
		if st.Status == StatusRunning && (st.BuilderAgentID == agentID || st.VerifierAgentID == agentID) {
			return true
		}
	}
	return false
}

// Start launches a new stateful Builder -> Verifier Cycle asynchronously and
// returns its initial State immediately.
func (e *Engine) Start(ctx context.Context, spec Spec) (State, error) {
	goal := strings.TrimSpace(spec.Goal)
	if goal == "" {
		return State{}, errors.New("cycle: goal is required")
	}
	if strings.TrimSpace(spec.Builder.Runner) == "" {
		spec.Builder.Runner = "axon"
	}
	if strings.TrimSpace(spec.Verifier.Runner) == "" {
		spec.Verifier.Runner = "axon"
	}
	maxR := spec.MaxRounds
	if maxR <= 0 {
		maxR = 3
	}
	if maxR > 8 {
		maxR = 8
	}
	n := e.seq.Add(1)
	id := fmt.Sprintf("cycle-%d", n)
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		if spec.Project != "" {
			name = fmt.Sprintf("%s (%s -> %s)", spec.Project, spec.Builder.Runner, spec.Verifier.Runner)
		} else {
			name = fmt.Sprintf("Cycle #%d (%s -> %s)", n, spec.Builder.Runner, spec.Verifier.Runner)
		}
	}

	now := time.Now()
	st := State{
		ID:           id,
		Name:         name,
		Project:      strings.TrimSpace(spec.Project),
		Cwd:          strings.TrimSpace(spec.Cwd),
		Goal:         goal,
		Builder:      spec.Builder,
		Verifier:     spec.Verifier,
		CurrentRound: 1,
		MaxRounds:    maxR,
		Phase:        "building",
		Status:       StatusRunning,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	cctx, cancel := context.WithCancel(context.Background())
	mc := &managedCycle{state: st, cancel: cancel}

	e.mu.Lock()
	e.cycles[id] = mc
	e.mu.Unlock()
	e.save()

	go e.runLoop(cctx, mc)
	_ = ctx
	return st, nil
}

// List returns all Cycles newest-first.
func (e *Engine) List() []State {
	e.saveMu.RLock()
	defer e.saveMu.RUnlock()
	return e.list()
}

func (e *Engine) list() []State {
	e.mu.RLock()
	out := make([]State, 0, len(e.cycles))
	for _, mc := range e.cycles {
		mc.mu.Lock()
		out = append(out, mc.state)
		mc.mu.Unlock()
	}
	e.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// Stop cancels one Cycle (or "all" active Cycles) and stops its worker sessions.
func (e *Engine) Stop(ctx context.Context, cycleID string) error {
	target := strings.TrimSpace(cycleID)
	e.mu.RLock()
	var list []*managedCycle
	if target == "" || strings.EqualFold(target, "all") {
		for _, mc := range e.cycles {
			mc.mu.Lock()
			running := mc.state.Status == StatusRunning
			mc.mu.Unlock()
			if running {
				list = append(list, mc)
			}
		}
	} else if mc, ok := e.cycles[target]; ok {
		list = append(list, mc)
	}
	e.mu.RUnlock()
	if len(list) == 0 && target != "" && !strings.EqualFold(target, "all") {
		return fmt.Errorf("cycle %q not found", cycleID)
	}

	for _, mc := range list {
		mc.mu.Lock()
		if mc.cancel != nil {
			mc.cancel()
		}
		bID := mc.state.BuilderAgentID
		bMach := mc.state.Builder.Machine
		vID := mc.state.VerifierAgentID
		vMach := mc.state.Verifier.Machine
		if mc.state.Status == StatusRunning {
			mc.state.Status = StatusStopped
			mc.state.Phase = "stopped"
			mc.state.UpdatedAt = time.Now()
		}
		mc.mu.Unlock()

		if bID != "" {
			if cp := e.plane(ctx, bMach); cp != nil {
				_ = cp.Stop(ctx, bID)
			}
		}
		if vID != "" {
			if cp := e.plane(ctx, vMach); cp != nil {
				_ = cp.Stop(ctx, vID)
			}
		}
	}
	e.save()
	return nil
}

func (e *Engine) runLoop(ctx context.Context, mc *managedCycle) {
	mc.mu.Lock()
	spec := mc.state
	mc.mu.Unlock()

	r := &cycleRun{Engine: e, mc: mc, spec: spec}
	if !r.spawnPair(ctx) {
		return
	}
	// Always retire the temporary verifier worker when the Cycle finishes.
	defer func() { _ = r.verifiers.Stop(context.Background(), r.verifierID) }()
	if !r.recordPair(ctx) {
		return
	}

	prompt := fmt.Sprintf(
		"[Cycle %s — Round 1/%d Builder]\nGoal: %s\n\nBuild and verify the requested changes cleanly in the workspace. Start or test any relevant preview/tests and summarize concretely what you built.",
		spec.ID, spec.MaxRounds, spec.Goal,
	)
	for round := 1; round <= spec.MaxRounds; round++ {
		next, again := r.round(ctx, round, prompt)
		if !again {
			return
		}
		prompt = next
	}
}

func (e *Engine) publishCycleOutcomeCard(
	cp control.ControlPlane,
	mc *managedCycle,
	builderAgentID string,
	prev *control.WorkCard,
	outcome Status,
	roundsUsed int,
	verifierNotes string,
) control.WorkCard {
	mc.mu.Lock()
	st := mc.state
	mc.mu.Unlock()

	card := control.WorkCard{
		AgentID: builderAgentID,
		Runner:  st.Builder.Runner,
		Project: st.Project,
		Cwd:     st.Cwd,
		CycleID: st.ID,
	}
	if prev != nil {
		card.Branch = prev.Branch
		card.LiveURL = prev.LiveURL
		card.DiffStat = prev.DiffStat
		card.DiffText = prev.DiffText
		card.Artifacts = prev.Artifacts
		card.CoreBullets = prev.CoreBullets
	}
	if outcome == StatusPassed {
		card.Kind = control.CardReview
		card.VerifyStatus = "pass"
		card.Headline = fmt.Sprintf("%s is done and checked", st.Name)
		card.Summary = fmt.Sprintf("Builder (%s) + Verifier (%s) completed cycle. %s", st.Builder.Runner, st.Verifier.Runner, verifierNotes)
	} else {
		card.Kind = control.CardDecision
		card.VerifyStatus = "fail"
		card.Headline = fmt.Sprintf("%s is still not right after %d rounds", st.Name, roundsUsed)
		card.Summary = verifierNotes
		card.Question = "Should I keep going, change direction, or leave it as it is?"
	}
	pub, err := cp.PublishCard(context.Background(), card)
	if err != nil {
		return card
	}
	return pub
}

// finish records the outcome, unless the Cycle was stopped first.
func (e *Engine) finish(mc *managedCycle, outcome Status, cardID string) {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	mc.mu.Lock()
	if mc.state.Status == StatusRunning {
		mc.state.Status = outcome
		mc.state.Phase = "done"
		mc.state.FinalCardID = cardID
		mc.state.UpdatedAt = time.Now()
	}
	mc.mu.Unlock()
	e.saveLocked()
}

func (e *Engine) failCycle(mc *managedCycle, err error) {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	mc.mu.Lock()
	if mc.state.Status == StatusRunning {
		mc.state.Status = StatusError
		mc.state.Phase = "error"
		mc.state.LastError = err.Error()
		mc.state.UpdatedAt = time.Now()
	}
	mc.mu.Unlock()
	e.saveLocked()
}

func (e *Engine) save() {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	e.saveLocked()
}

func (e *Engine) saveLocked() {
	if e.persist == nil {
		return
	}
	list := e.list()
	if raw, err := json.Marshal(list); err == nil {
		e.persist.SaveCyclesBlob(raw)
	}
}

// RegisterRoutes mounts GET /v1/cycles, POST /v1/cycles, and DELETE /v1/cycles/{id}
// on mux.
func (e *Engine) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/cycles", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(e.List())
	})
	mux.HandleFunc("POST /v1/cycles", func(w http.ResponseWriter, r *http.Request) {
		var spec Spec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			http.Error(w, "invalid cycle JSON", http.StatusBadRequest)
			return
		}
		st, err := e.Start(r.Context(), spec)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("DELETE /v1/cycles/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := e.Stop(r.Context(), r.PathValue("id")); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
