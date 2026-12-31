package cycle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/env/control"
)

// cycleRun is one Cycle in progress: its Builder and Verifier sessions.
type cycleRun struct {
	*Engine
	mc   *managedCycle
	spec State // as it was when the run started

	builders, verifiers   control.ControlPlane
	builderID, verifierID string
}

// spawnPair starts the persistent Builder and Verifier sessions, idle so that
// turns are tracked cleanly.
func (r *cycleRun) spawnPair(ctx context.Context) bool {
	b, v := r.spec.Builder, r.spec.Verifier
	r.builders, r.verifiers = r.plane(ctx, b.Machine), r.plane(ctx, v.Machine)
	if r.builders == nil {
		r.failCycle(r.mc, fmt.Errorf("builder machine %q is not reachable", b.Machine))
		return false
	}
	if r.verifiers == nil {
		r.failCycle(r.mc, fmt.Errorf("verifier machine %q is not reachable", v.Machine))
		return false
	}

	builder, err := r.builders.Spawn(ctx, control.SpawnSpec{
		Name:        r.spec.ID + "-builder",
		Runner:      b.Runner,
		Machine:     b.Machine,
		Project:     r.spec.Project,
		Cwd:         r.spec.Cwd,
		Model:       b.Model,
		NoReasoning: true,
	})
	if err != nil {
		r.failCycle(r.mc, fmt.Errorf("spawn builder (%s): %w", b.Runner, err))
		return false
	}
	r.builderID = builder.ID

	verifier, err := r.verifiers.Spawn(ctx, control.SpawnSpec{
		Name:        r.spec.ID + "-verifier",
		Role:        RoleVerifier,
		Runner:      v.Runner,
		Machine:     v.Machine,
		Project:     r.spec.Project,
		Cwd:         r.spec.Cwd,
		Model:       v.Model,
		NoReasoning: true,
	})
	if err != nil {
		_ = r.builders.Stop(context.Background(), r.builderID)
		r.failCycle(r.mc, fmt.Errorf("spawn verifier (%s): %w", v.Runner, err))
		return false
	}
	r.verifierID = verifier.ID
	return true
}

// recordPair saves who works on the Cycle. It reports false when the Cycle was
// stopped while spawning: Stop could not see the builder yet, so retire it here.
func (r *cycleRun) recordPair(ctx context.Context) bool {
	r.mc.mu.Lock()
	if ctx.Err() != nil {
		r.mc.mu.Unlock()
		_ = r.builders.Stop(context.Background(), r.builderID)
		return false
	}
	r.mc.state.BuilderAgentID = r.builderID
	r.mc.state.VerifierAgentID = r.verifierID
	r.mc.state.UpdatedAt = time.Now()
	r.mc.mu.Unlock()
	r.save()
	return true
}

// update changes the Cycle's state and saves it.
func (r *cycleRun) update(change func(st *State)) {
	r.mc.mu.Lock()
	change(&r.mc.state)
	r.mc.state.UpdatedAt = time.Now()
	r.mc.mu.Unlock()
	r.save()
}

// round runs one build and its review. It returns the next build prompt, and
// whether there is a next round.
func (r *cycleRun) round(ctx context.Context, round int, prompt string) (next string, again bool) {
	if ctx.Err() != nil {
		return "", false
	}
	r.update(func(st *State) { st.CurrentRound, st.Phase = round, "building" })
	built, err := r.runAndWaitTurn(ctx, r.builders, r.builderID, prompt)
	if err != nil {
		if ctx.Err() == nil {
			r.failCycle(r.mc, fmt.Errorf("builder round %d: %w", round, err))
		}
		return "", false
	}

	// The latest WorkCard for the Builder (from ProofHook or manual PublishCard)
	// goes to the Verifier as proof.
	card := latestCardForAgent(ctx, r.builders, r.builderID)
	r.update(func(st *State) { st.Phase = "verifying" })
	review, err := r.runAndWaitTurn(ctx, r.verifiers, r.verifierID, buildVerifierPrompt(r.spec.Goal, round, r.spec.MaxRounds, built, card))
	if err != nil {
		if ctx.Err() == nil {
			r.failCycle(r.mc, fmt.Errorf("verifier round %d: %w", round, err))
		}
		return "", false
	}
	if ctx.Err() != nil {
		return "", false // stopped as the verdict came in
	}

	log := RoundLog{
		Round:           round,
		BuilderSummary:  built.LastSummary,
		VerifierVerdict: "REVISE",
		VerifierNotes:   review.LastSummary,
		CompletedAt:     time.Now(),
	}
	passed := parseVerdictPass(fullReply(review))
	if passed {
		log.VerifierVerdict = "PASS"
	}
	if card != nil {
		log.CardID = card.ID
	}
	r.update(func(st *State) { st.Rounds = append(st.Rounds, log) })

	if !passed && round < r.spec.MaxRounds {
		return fmt.Sprintf(
			"[Cycle %s — Round %d/%d Revision Required]\nOriginal Goal: %s\n\nThe Verifier (%s) reviewed your Round %d output and requested these concrete fixes:\n%s\n\nApply every fix cleanly and verify.",
			r.spec.ID, round+1, r.spec.MaxRounds, r.spec.Goal, r.spec.Verifier.Runner, round, fullReply(review),
		), true
	}
	outcome := StatusNeedsHuman
	if passed {
		outcome = StatusPassed
	}
	final := r.publishCycleOutcomeCard(r.builders, r.mc, r.builderID, card, outcome, round, review.LastSummary)
	r.finish(r.mc, outcome, final.ID)
	return "", false
}

func (e *Engine) runAndWaitTurn(ctx context.Context, cp control.ControlPlane, agentID, prompt string) (control.AgentState, error) {
	before, err := cp.Get(ctx, agentID)
	if err != nil {
		return control.AgentState{}, err
	}
	wantTurn := before.Turn + 1
	if _, err := cp.Send(ctx, agentID, control.SendRequest{Prompt: prompt, Mode: control.ModeQueue}); err != nil {
		return control.AgentState{}, err
	}
	for {
		select {
		case <-ctx.Done():
			return control.AgentState{}, ctx.Err()
		case <-time.After(e.pollDur):
		}
		cur, err := cp.Get(ctx, agentID)
		if err != nil {
			return control.AgentState{}, err
		}
		if cur.Turn >= wantTurn && cur.Status == control.StatusError {
			return cur, errors.New(cur.LastError)
		}
		if cur.Turn >= wantTurn && cur.Status == control.StatusIdle && cur.QueueDepth == 0 {
			return cur, nil
		}
	}
}

func latestCardForAgent(ctx context.Context, cp control.ControlPlane, agentID string) *control.WorkCard {
	cards, err := cp.ListCards(ctx, false)
	if err != nil {
		return nil
	}
	for i := range cards {
		if strings.EqualFold(cards[i].AgentID, agentID) {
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

func parseVerdictPass(summary string) bool {
	up := strings.ToUpper(summary)
	if strings.Contains(up, "VERDICT: REVISE") || strings.Contains(up, "VERDICT: FAIL") {
		return false
	}
	return strings.Contains(up, "VERDICT: PASS")
}
