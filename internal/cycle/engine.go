// Package cycle checks work: an agent spawned with a check builds, a second
// agent looks at the result, and they repeat until it passes or a person has to
// decide. To everyone else the pair is one ordinary agent, the builder: it is
// found, steered and stopped like any other.
package cycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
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
	Runner  string `json:"runner"`
	Machine string `json:"machine,omitempty"` // e.g. "zperson", "lab" ("" = local)
	Model   string `json:"model,omitempty"`
	Role    string `json:"role,omitempty"`
	Any     bool   `json:"any,omitempty"` // Axon chose the runner, so it may choose another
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
	More            string      `json:"more,omitempty"` // what the user said while it was running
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
	Instead         string      `json:"instead,omitempty"` // the runner that could check instead, if the user agrees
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
	saveMu   sync.RWMutex
	mu       sync.RWMutex
	cycles   map[string]*managedCycle
	pollDur  time.Duration // the first wait between two looks at an agent
	patience time.Duration // how long a silent machine is waited for
	cut      map[string]string
}

type managedCycle struct {
	mu    sync.Mutex
	state State
}

// NewEngine creates a Cycle Engine backed by local ControlPlane and optional
// peer resolver + durable blob persistence.
func NewEngine(local control.ControlPlane, resolve PlaneResolver, persist BlobPersistence) *Engine {
	e := &Engine{
		local:    local,
		resolve:  resolve,
		persist:  persist,
		cycles:   map[string]*managedCycle{},
		pollDur:  40 * time.Millisecond,
		patience: 2 * time.Minute,
		cut:      map[string]string{},
	}
	if persist != nil {
		if raw := persist.LoadCyclesBlob(); len(raw) > 0 {
			var saved []State
			if json.Unmarshal(raw, &saved) == nil {
				var maxSeq uint64
				for _, st := range saved {
					if st.Status == StatusRunning {
						st.Status = StatusStopped
						st.Phase = cutOff
						e.cut[st.BuilderAgentID] = st.Goal
						// Nobody would hear its verdict any more.
						go e.dismiss(st)
					}
					mc := &managedCycle{state: st}
					e.cycles[st.ID] = mc
					var n uint64
					if _, err := fmt.Sscanf(st.ID, "cycle-%d", &n); err == nil && n > maxSeq {
						maxSeq = n
					}
				}
				e.seq.Store(maxSeq)
				e.save()
			}
		}
	}
	return e
}

// cutOff is the phase of a Cycle that a restart ended.
const cutOff = "interrupted_by_restart"

// CutOff is the work that the last restart ended: the agent and its goal.
func (e *Engine) CutOff() map[string]string { return e.cut }

// GoOn goes on with the last Cycle of a builder, with what the user said about
// it. No words are a plain yes, and mean only work that ended before it was
// right: a restart ended it, something broke, or the rounds ran out. What the
// builder changes then is checked like before. Words said while it is being
// worked on go to the builder at once, and the check is for all of it.
func (e *Engine) GoOn(ctx context.Context, builderID, words string) (bool, error) {
	var mc *managedCycle
	for _, st := range e.List() { // newest first
		if st.BuilderAgentID == builderID {
			if words != "" || st.More != "" || st.Status == StatusError || st.Status == StatusNeedsHuman || st.Phase == cutOff {
				e.mu.RLock()
				mc = e.cycles[st.ID]
				e.mu.RUnlock()
			}
			break
		}
	}
	if mc == nil {
		return false, nil
	}
	builder, err := e.local.Get(ctx, builderID)
	if err != nil || builder.Status == control.StatusStopped {
		return false, nil // gone: somebody new takes it over
	}
	mc.mu.Lock()
	if words = strings.TrimSpace(mc.state.More + "\n" + words); mc.state.Status == StatusRunning {
		mc.state.More = words
		mc.mu.Unlock()
		e.save()
		return true, nil
	}
	mc.state.More = ""
	st := mc.state
	mc.state.Status = StatusRunning // a second yes finds nothing to do
	mc.mu.Unlock()
	first := "The user wants you to go on with this work, which ended before it was right. See what is there already."
	if words != "" {
		first = "The user looked at the result and says: " + words + "\nDo what they want now, which may be nothing. What was asked before:"
	}
	first += "\nGoal: " + st.Goal
	if n := len(st.Rounds); n > 0 && st.Rounds[n-1].VerifierVerdict == "REVISE" {
		first += "\n\nWhat the check last found wrong:\n" + st.Rounds[n-1].VerifierNotes
	}
	if words == "" && st.Instead != "" && !builder.LimitOver() {
		st.Verifier.Runner, st.Verifier.Model = st.Instead, ""
	}
	verifier, err := e.hire(ctx, builder, &st.Verifier)
	mc.mu.Lock()
	if err != nil {
		mc.state.Status = st.Status
		mc.mu.Unlock()
		e.save()
		return true, err
	}
	mc.state.VerifierAgentID = verifier.id
	mc.state.Builder.Runner, mc.state.Verifier, mc.state.Instead = builder.Runner, st.Verifier, ""
	if words != "" {
		mc.state.Goal = ended(mc.state.Goal) + "\nLater the user said: " + words
	}
	mc.state.CurrentRound, mc.state.Phase = 1, "building"
	mc.state.FinalCardID, mc.state.LastError = "", ""
	mc.state.UpdatedAt = time.Now()
	mc.mu.Unlock()
	e.save()
	var was *State
	if words != "" {
		was = &st
	}
	go e.runLoop(context.Background(), mc, member{e.local, builderID}, verifier, first, was)
	return true, nil
}

// hire starts the agent that checks a builder's work.
func (e *Engine) hire(ctx context.Context, builder control.AgentState, check *StageRunner) (member, error) {
	there := e.plane(ctx, check.Machine)
	if there == nil {
		return member{}, fmt.Errorf("%s cannot be reached to check the work, so nothing was started", check.Machine)
	}
	look := control.SpawnSpec{Name: builder.Name + " check", For: builder.ID, Role: RoleVerifier, Runner: check.Runner,
		Machine: check.Machine, Project: builder.Project, Cwd: builder.Cwd, Model: check.Model, NoReasoning: true}
	if there != e.local {
		look.Cwd = "" // a path here means nothing there: the project is found by name
	}
	if check.Any {
		look.Runner, look.Not = "", builder.Runner
	}
	verifier, err := there.Spawn(ctx, look)
	if err != nil {
		return member{}, fmt.Errorf("the checking agent (%s) did not start: %w", check.Runner, err)
	}
	check.Runner = verifier.Runner
	return member{there, verifier.ID}, nil
}

// dismiss stops the checking agent of a Cycle that a restart ended.
func (e *Engine) dismiss(st State) {
	ctx, cancel := context.WithTimeout(context.Background(), e.patience)
	defer cancel()
	if there := e.plane(ctx, st.Verifier.Machine); there != nil && st.VerifierAgentID != "" {
		_ = there.Stop(ctx, st.VerifierAgentID)
	}
}

// plane is the ControlPlane for machine, or nil when no such machine answers:
// work meant for another machine never runs here instead.
func (e *Engine) plane(ctx context.Context, machine string) control.ControlPlane {
	if e.resolve != nil && strings.TrimSpace(machine) != "" {
		return e.resolve(ctx, machine)
	}
	return e.local
}

// Working reports whether the checked work of a builder is still under way.
func (e *Engine) Working(builderID string) bool {
	return slices.ContainsFunc(e.list(), func(st State) bool {
		return st.BuilderAgentID == builderID && st.Status == StatusRunning
	})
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

// Start spawns the builder spec describes, with an agent that checks its work,
// and returns the builder. It is control.Manager's answer to a spec with Check.
func (e *Engine) Start(ctx context.Context, spec control.SpawnSpec) (control.AgentState, error) {
	var none control.AgentState
	goal, check := strings.TrimSpace(spec.InitialPrompt), control.Check{}
	if goal == "" {
		return none, fmt.Errorf("%w: checked work needs a goal", control.ErrEmptyPrompt)
	}
	if spec.Check != nil {
		check = *spec.Check
	}
	if check.Rounds <= 0 {
		check.Rounds = 3
	}
	check.Rounds = min(check.Rounds, 8)
	if e.plane(ctx, check.Machine) == nil { // before anything is built
		return none, fmt.Errorf("%s cannot be reached to check the work, so nothing was started", check.Machine)
	}

	spec.Check, spec.InitialPrompt = nil, "" // the first round tells it
	builder, err := e.local.Spawn(ctx, spec)
	if err != nil {
		return none, err
	}
	checker := StageRunner{Runner: strings.ToLower(strings.TrimSpace(check.Runner)), Machine: check.Machine, Model: check.Model}
	checker.Any = checker.Runner == "" && checker.Model == ""
	verifier, err := e.hire(ctx, builder, &checker)
	if err != nil {
		_ = e.local.Stop(context.WithoutCancel(ctx), builder.ID)
		return none, err
	}

	now := time.Now()
	mc := &managedCycle{state: State{
		ID:              fmt.Sprintf("cycle-%d", e.seq.Add(1)),
		Name:            builder.Name,
		Project:         builder.Project,
		Cwd:             builder.Cwd,
		Goal:            goal,
		Builder:         StageRunner{Runner: builder.Runner, Model: builder.Model},
		Verifier:        checker,
		BuilderAgentID:  builder.ID,
		VerifierAgentID: verifier.id,
		CurrentRound:    1,
		MaxRounds:       check.Rounds,
		Phase:           "building",
		Status:          StatusRunning,
		CreatedAt:       now,
		UpdatedAt:       now,
	}}
	e.mu.Lock()
	e.cycles[mc.state.ID] = mc
	e.mu.Unlock()
	e.save()
	go e.runLoop(context.Background(), mc, member{e.local, builder.ID}, verifier, "Goal: "+goal, nil)
	builder.Status = control.StatusWorking
	return builder, nil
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

// member is one of the two agents, and where it is reached.
type member struct {
	control.ControlPlane
	id string
}

func (m member) stop() { _ = m.Stop(context.Background(), m.id) }

// errLetGo means that somebody stopped one of the two. Then both are done.
var errLetGo = errors.New("stopped")

// errHalted means that the user broke off what one of the two was at. That ends
// the checked work, and the builder stays for whatever they say next.
var errHalted = errors.New("broken off")

// errMore means that the user said something while one of the two was busy.
var errMore = errors.New("the user said more")

// saidMore is whether the user said something that nobody took up yet.
func (mc *managedCycle) saidMore() bool {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.state.More != ""
}

// giveUp ends a Cycle that cannot go on, and says so. Being stopped is no failure.
func (e *Engine) giveUp(mc *managedCycle, builder, broke member, prev *control.WorkCard, what string, round int, err error) {
	if errors.Is(err, errLetGo) || errors.Is(err, errHalted) {
		if errors.Is(err, errLetGo) {
			builder.stop()
		}
		e.end(mc, StatusStopped, "stopped", "", "")
		return
	}
	why := []rune(err.Error())
	if len(why) > 200 {
		why = append(why[:200], '…')
	}
	question, headline := "Shall I try again?", what+": "+string(why)
	if st, err := broke.Get(context.Background(), broke.id); err == nil && st.Status == control.StatusError {
		question = st.WayOn()
		if broke.id != builder.id {
			mc.mu.Lock()
			mc.state.Instead = st.Instead
			mc.mu.Unlock()
		}
		if waits := st.Waits(""); waits != "" {
			headline = "has to wait: " + waits
			if broke.id != builder.id {
				headline = "is built, but the check has to wait: " + waits
				if g, ok := e.local.(interface {
					GoOnAt(string, time.Time, string) error
				}); ok {
					defer func() { _ = g.GoOnAt(builder.id, st.GoesOn, st.SignIn) }()
				}
			}
		}
	}
	card := e.publishCycleOutcomeCard(builder, mc, builder.id, prev, StatusError, round, headline, question)
	e.end(mc, StatusError, "error", card.ID, fmt.Sprintf("round %d: %v", round, err))
}

// runLoop has the builder build and the verifier check until the work is right
// or the rounds run out. was is how the Cycle stood before the user said
// something about it, which may ask for nothing.
func (e *Engine) runLoop(ctx context.Context, mc *managedCycle, builder, verifier member, first string, was *State) {
	mc.mu.Lock()
	specSnap := mc.state
	mc.mu.Unlock()
	defer verifier.stop()

	nextBuildPrompt := fmt.Sprintf(
		"[Cycle %s — Round 1/%d Builder]\n%s\n\nBuild and verify the requested changes cleanly in the workspace. Start or test any relevant preview/tests and summarize concretely what you built.",
		specSnap.ID, specSnap.MaxRounds, first,
	)

	lastCard := latestCardForAgent(ctx, builder, builder.id)
	mode, wrong := control.ModeQueue, false

	// takeUp makes what the user said meanwhile part of the goal and has the
	// builder do it now. Whatever was being built or checked is out of date.
	takeUp := func(round int) {
		mc.mu.Lock()
		words := mc.state.More
		mc.state.Goal = ended(mc.state.Goal) + "\nLater the user said: " + words
		mc.state.More = ""
		specSnap = mc.state
		mc.mu.Unlock()
		was, mode, wrong = nil, control.ModeSteer, false
		nextBuildPrompt = fmt.Sprintf(
			"[Cycle %s — Round %d/%d Builder]\nThe user says, while this is being worked on: %s\nTake that in and finish all of it.\nGoal: %s",
			specSnap.ID, round, specSnap.MaxRounds, words, specSnap.Goal,
		)
	}

	for round := 1; round <= specSnap.MaxRounds; round++ {
		mc.mu.Lock()
		mc.state.CurrentRound = round
		mc.state.Phase = "building"
		mc.state.UpdatedAt = time.Now()
		mc.mu.Unlock()
		e.save()

		// Step A: Builder Turn
		bState, err := e.runAndWaitTurn(ctx, mc, builder, verifier, nextBuildPrompt, specSnap.Goal, mode, wrong)
		if errors.Is(err, errMore) {
			takeUp(round)
			round--
			continue
		}
		mode, wrong = control.ModeQueue, true
		if err != nil {
			e.giveUp(mc, builder, builder, lastCard, "stopped", round, err)
			return
		}

		// Grab latest WorkCard emitted for Builder (from ProofHook or manual PublishCard).
		older := lastCard
		lastCard = latestCardForAgent(ctx, builder, builder.id)

		if was != nil && round == 1 && (older == nil || lastCard == nil || older.ID != lastCard.ID) && changedNothing(lastCard) {
			card := *lastCard // hidden so far, as a step
			card.ID, card.CycleID = "", specSnap.ID
			card, _ = builder.PublishCard(ctx, card)
			mc.mu.Lock()
			mc.state.Goal = was.Goal
			mc.mu.Unlock()
			e.end(mc, was.Status, was.Phase, card.ID, was.LastError)
			return
		}

		mc.mu.Lock()
		mc.state.Phase = "verifying"
		mc.state.UpdatedAt = time.Now()
		mc.mu.Unlock()
		e.save()

		// Step B: Verifier Turn (receives full Proof Handoff Packet!)
		verifyPrompt := buildVerifierPrompt(specSnap.Goal, round, specSnap.MaxRounds, bState, lastCard)
		vState, err := e.runAndWaitTurn(ctx, mc, verifier, builder, verifyPrompt, specSnap.Goal, control.ModeQueue, false)
		notes := fullReply(vState)
		passed, clear := readVerdict(notes)
		if err == nil && !clear {
			vState, err = e.runAndWaitTurn(ctx, mc, verifier, builder, "Your answer has no verdict. Reply with `VERDICT: PASS` or `VERDICT: REVISE` as the first line, then what is still broken or missing, if anything.", specSnap.Goal, control.ModeQueue, false)
			notes = fullReply(vState)
			if passed, clear = readVerdict(notes); err == nil && !clear {
				err = errors.New("the checker did not say whether it is right")
			}
		}
		if errors.Is(err, errMore) || err == nil && mc.saidMore() {
			_ = verifier.Interrupt(ctx, verifier.id)
			takeUp(round)
			round--
			continue
		}
		if err != nil {
			e.giveUp(mc, builder, verifier, lastCard, "is built, but the check could not finish", round, err)
			return
		}

		if passed && lastCard != nil && lastCard.VerifyStatus == "fail" {
			passed = false // the reviewer's word does not outweigh what was seen
			notes = "The reviewer was content, but this was found when checking: " + lastCard.Checked
			vState.LastSummary = notes
		}
		verdictStr := "REVISE"
		if passed {
			verdictStr = "PASS"
		}
		cardID := ""
		if lastCard != nil {
			cardID = lastCard.ID
		}

		rLog := RoundLog{
			Round:           round,
			BuilderSummary:  bState.LastSummary,
			CardID:          cardID,
			VerifierVerdict: verdictStr,
			VerifierNotes:   vState.LastSummary,
			CompletedAt:     time.Now(),
		}
		mc.mu.Lock()
		mc.state.Rounds = append(mc.state.Rounds, rLog)
		mc.state.UpdatedAt = time.Now()
		mc.mu.Unlock()
		e.save()

		if passed {
			finalCard := e.publishCycleOutcomeCard(builder, mc, builder.id, lastCard, StatusPassed, round, vState.LastSummary, "")
			e.end(mc, StatusPassed, "done", finalCard.ID, "")
			return
		}

		if round < specSnap.MaxRounds {
			nextBuildPrompt = fmt.Sprintf(
				"[Cycle %s — Round %d/%d Revision Required]\nOriginal Goal: %s\n\nThe Verifier (%s) reviewed your Round %d output and requested these concrete fixes:\n%s\n\nApply every fix cleanly and verify.",
				specSnap.ID, round+1, specSnap.MaxRounds, specSnap.Goal, specSnap.Verifier.Runner, round, notes,
			)
		} else {
			finalCard := e.publishCycleOutcomeCard(builder, mc, builder.id, lastCard, StatusNeedsHuman, round, vState.LastSummary,
				"Should I keep going, change direction, or leave it as it is?")
			e.end(mc, StatusNeedsHuman, "done", finalCard.ID, "")
			return
		}
	}
}

// runAndWaitTurn gives who a prompt and waits for the answer. It looks often at
// first and then once a second, and a machine that drops off the network for a
// moment is waited for. wrong says that who's last answer was not right. It ends
// early, with errMore, when the user says something.
func (e *Engine) runAndWaitTurn(ctx context.Context, mc *managedCycle, who, partner member, prompt, about string, mode control.SendMode, wrong bool) (control.AgentState, error) {
	pause, silent := e.pollDur, time.Duration(0)
	look := func(m member) (control.AgentState, error) {
		for {
			tried := time.Now()
			st, err := m.Get(ctx, m.id)
			switch {
			case errors.Is(err, control.ErrNotFound), err == nil && st.Status == control.StatusStopped:
				return st, errLetGo
			case err == nil:
				silent = 0
				return st, nil
			case ctx.Err() != nil || silent > e.patience:
				return st, err
			}
			time.Sleep(pause)
			pause = min(pause*3/2, time.Second)
			// One try counts for half at most: while this machine sleeps, nobody else is silent.
			silent += min(time.Since(tried), e.patience/2)
		}
	}
	before, err := look(who)
	if err != nil {
		return before, err
	}
	other, err := look(partner)
	if err != nil {
		return before, err
	}
	if _, err := who.Send(ctx, who.id, control.SendRequest{Prompt: prompt, Mode: mode, Continues: true, Round: true, About: about, Wrong: wrong}); err != nil {
		if errors.Is(err, control.ErrNotFound) {
			err = errLetGo
		}
		return before, err
	}
	for {
		time.Sleep(pause)
		pause = min(pause*3/2, time.Second)
		cur, err := look(who)
		if err != nil {
			return cur, err
		}
		now, err := look(partner)
		if err != nil {
			return cur, err
		}
		if mc.saidMore() {
			return cur, errMore
		}
		began, resting := cur.Turn > before.Turn, cur.QueueDepth == 0
		switch {
		case cur.Halted && (began || !before.Halted), now.Halted && !other.Halted:
			return cur, errHalted
		case began && cur.Status == control.StatusError:
			return cur, errors.New(cur.LastError)
		case began && resting && cur.Status == control.StatusIdle:
			return cur, nil
		case !began && resting && cur.Status == control.StatusIdle:
			return cur, errors.New("its machine restarted in the middle of the work")
		}
	}
}

// changedNothing is whether it is certain that a turn left every file alone, and
// said so.
func changedNothing(c *control.WorkCard) bool {
	return c != nil && c.Before != "" && c.Before == c.After && c.Checked != control.NothingChanged
}

func latestCardForAgent(ctx context.Context, cp control.ControlPlane, agentID string) *control.WorkCard {
	cards, err := cp.ListCards(ctx, false)
	if err != nil {
		return nil
	}
	for i := range cards {
		// How a Cycle came out says nothing about what was made since.
		if strings.EqualFold(cards[i].AgentID, agentID) && cards[i].CycleID == "" {
			cpCard := cards[i]
			return &cpCard
		}
	}
	return nil
}

func buildVerifierPrompt(goal string, round, maxRounds int, bState control.AgentState, card *control.WorkCard) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Cycle Verification — Round %d/%d]\nUser Goal: %s\nBuilder (%s) Summary: %s\n",
		round, maxRounds, goal, bState.Runner, fullReply(bState))
	if card != nil {
		if card.LiveURL != "" {
			fmt.Fprintf(&b, "Live Preview URL: %s\n", card.LiveURL)
		}
		if card.Checked != "" {
			fmt.Fprintf(&b, "Checked from outside: %s\n", card.Checked)
		}
		if card.DiffStat != "" {
			fmt.Fprintf(&b, "Git Diff Stat:\n%s\n", card.DiffStat)
		}
		for _, a := range card.Artifacts {
			if a.Type == "image" && a.Path != "" {
				fmt.Fprintf(&b, "Captured Screenshot (%s): %s\n", a.Caption, a.Path)
			}
		}
	}
	b.WriteString("\nInspect the workspace, tests, and any live preview/screenshots. Reply starting with EXACTLY `VERDICT: PASS` if the goal is genuinely met and working cleanly, OR `VERDICT: REVISE` followed by concise bullet points of what is still broken or missing.")
	return b.String()
}

// fullReply is the agent's whole answer. A machine on an older version sends
// only the short summary.
func fullReply(st control.AgentState) string {
	if st.LastReply != "" {
		return st.LastReply
	}
	return st.LastSummary
}

// verdictWord finds the word after "verdict", however it is dressed up:
// "**Verdict:** pass" says what "VERDICT: PASS" does.
var verdictWord = regexp.MustCompile(`(?i)\bverdict\b[^\pL]*(\pL+)`)

// readVerdict says whether the checker was content. clear is false when it
// gave no verdict, which must not count as one.
func readVerdict(reply string) (pass, clear bool) {
	for _, m := range verdictWord.FindAllStringSubmatch(reply, -1) {
		switch strings.ToUpper(m[1]) {
		case "PASS", "PASSED", "PASSES":
			pass, clear = true, true
		case "REVISE", "FAIL", "FAILED", "FAILS":
			return false, true
		}
	}
	return pass, clear
}

// withoutVerdict is what a checker said, without the line that is for Axon.
func withoutVerdict(notes string) string {
	var keep []string
	for _, l := range strings.Split(notes, "\n") {
		if !strings.HasPrefix(strings.ToUpper(strings.Trim(l, " *`#")), "VERDICT") {
			keep = append(keep, l)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

func (e *Engine) publishCycleOutcomeCard(
	cp control.ControlPlane,
	mc *managedCycle,
	builderAgentID string,
	prev *control.WorkCard,
	outcome Status,
	roundsUsed int,
	verifierNotes string,
	question string,
) control.WorkCard {
	mc.mu.Lock()
	st := mc.state
	mc.mu.Unlock()

	card := control.WorkCard{
		AgentID:  builderAgentID,
		Runner:   st.Builder.Runner,
		Project:  st.Project,
		Cwd:      st.Cwd,
		CycleID:  st.ID,
		Question: question,
	}
	if prev != nil {
		card.Branch = prev.Branch
		card.LiveURL = prev.LiveURL
		card.DiffStat = prev.DiffStat
		card.DiffText = prev.DiffText
		card.Artifacts = prev.Artifacts
		card.CoreBullets = prev.CoreBullets
		card.Checked = prev.Checked
		card.Before, card.After = prev.Before, prev.After
	}
	switch outcome {
	case StatusError:
		card.Kind = control.CardError
		card.Headline = st.Name + " " + verifierNotes
	case StatusPassed:
		card.Kind = control.CardReview
		card.VerifyStatus = "pass"
		card.Headline = fmt.Sprintf("%s is done and checked", st.Name)
		if prev != nil {
			card.Summary = prev.Summary // what was done, not who checked it
			if did := strings.TrimSpace(prev.Headline); did != "" {
				// The headline is all that is said aloud.
				card.Headline = ended(did) + " It's checked."
			}
		}
		if said := withoutVerdict(verifierNotes); said != "" {
			card.Summary = strings.TrimSpace(card.Summary + "\n" + said)
		}
	default:
		card.Kind = control.CardDecision
		card.VerifyStatus = "fail"
		card.Headline = fmt.Sprintf("%s is still not right after %d rounds", st.Name, roundsUsed)
		card.Summary = withoutVerdict(verifierNotes)
	}
	pub, err := cp.PublishCard(context.Background(), card)
	if err != nil {
		return card
	}
	return pub
}

// end records how the Cycle came out.
func (e *Engine) end(mc *managedCycle, outcome Status, phase, cardID, trouble string) {
	e.saveMu.Lock()
	mc.mu.Lock()
	mc.state.Status, mc.state.Phase = outcome, phase
	mc.state.FinalCardID, mc.state.LastError = cardID, trouble
	mc.state.UpdatedAt = time.Now()
	if outcome == StatusStopped {
		mc.state.More = ""
	}
	st := mc.state
	mc.mu.Unlock()
	e.saveLocked()
	e.saveMu.Unlock()
	if st.More == "" {
		return
	}
	ctx := context.Background()
	if took, err := e.GoOn(ctx, st.BuilderAgentID, ""); err != nil || !took {
		_, _ = e.local.PublishCard(ctx, control.WorkCard{
			AgentID: st.BuilderAgentID, CycleID: st.ID, Kind: control.CardError,
			Headline: "I could not go on with what you said about " + st.Name, Summary: "You said: " + st.More,
		})
	}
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

// ended closes a sentence, so that another can follow it.
func ended(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s[len(s)-1:], ".!?") || strings.HasSuffix(s, "…") {
		return s
	}
	return s + "."
}
