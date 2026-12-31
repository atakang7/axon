package axon

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/atakang7/axon/v2/runtime/playbook"
)

// crew is the workflow around the turn loop: the brother who sets the
// direction, the council that judges the result, the background writer behind
// delegate_file, and what a finished run teaches. None of it is known to the
// loop: it is reached through the tools that need it; see just_tools.go.
type crew struct {
	*Agent
	*crewState
}

// crewState is what the workflow remembers between hooks. All of it belongs
// to one run: startRun begins it afresh.
type crewState struct {
	brotherMu sync.Mutex
	brother   *pendingBrother // the run's spec call, answered in the background
	run       runSpend        // spend at the start of the run; see brother.go
	ideal     string          // pinned ideal from brother's last ideal check

	routed      bool // the delegate route was already suggested
	driftAt     int  // writes at the last ideal check
	reviewNotes int  // times the turn was sent back for review
}

func (a *Agent) crew() crew { return crew{Agent: a, crewState: &a.crewState} }

// startRun forgets the previous request.
func (a crew) startRun() {
	a.resetBrother()
	a.markRunStart()
	a.ideal = ""
	a.routed, a.driftAt = false, 0
}

// noteBeforeCall is what the model should hear before its next call, or "".
// The route is chosen once the files are read, so that is when it is said: in
// the system prompt alone the model started drafting RFC code itself in half
// the runs, and beside the request it outranked it.
func (a crew) noteBeforeCall() string {
	if a.routed || !a.routeDue() {
		return ""
	}
	a.routed = true
	return a.routeNoteText()
}

// resumeWithHelp continues the turn when a delegate or brother it was waiting
// for has answered. The answer goes into the session history, not into the
// ephemeral turnNote, which vanishes after one tool call and leaves the model
// thinking it never came. It returns what the user
// is told, or "" when nothing came.
func (a crew) resumeWithHelp(ctx context.Context) string {
	if a.delegatePending() {
		if res := a.delegateResult(ctx, true); res != "" {
			a.session.Append(Msg{Role: "user", Content: res})
			return "delegate_file landed; resuming"
		}
	}
	// Work that passed its checks does not wait for a late answer unless this
	// is a visual/contract run (where passing a non-visual helper test before
	// brother locks the contract is only pre-brother prep).
	wait := a.session.verification().state != "verified" || a.reviews().reviewState().changed ||
		a.visualRun() || strings.TrimSpace(a.settings.Review.Contract) != ""
	ans := a.brotherAnswer(ctx, wait)
	if ans == "" {
		return ""
	}
	a.session.Append(Msg{
		Role:    "user",
		Content: brotherArrivedNote + "; proceed using it (do not wait again):" + ans,
	})
	return "brother answered; resuming with brother's direction"
}

// reviewBeforeDone sends a visual change back (note) until its reviewers
// passed it or the rounds are spent; then outcome says how the review ended.
// Both are empty when nothing is left to review. justWrote says a visual file
// was written in the call being answered, so nobody has seen it.
func (a crew) reviewBeforeDone(justWrote bool) (note, outcome string) {
	if !a.hasCouncil() || a.settings.Goals.DisableNudges {
		return "", ""
	}
	st, hasBrother := a.reviews().reviewState(), a.brotherTool() != ""
	if justWrote {
		st = reviewState{changed: true}
	}
	if a.councilCount() >= a.councilBudget() {
		// The council budget is spent, so further council calls are refused;
		// don't bounce the model for a call it cannot make.
		st.judged, st.judgePass = true, true
	}
	if st.done(hasBrother) {
		return "", ""
	}
	maxRounds := a.settings.Review.MaxRounds
	if maxRounds <= 0 {
		maxRounds = max(a.reviewLimit(), playbook.ReviewRounds)
	}
	if a.reviewNotes < maxRounds {
		a.reviewNotes++
		return st.nextReviewNote(a.settings.Review.Contract, hasBrother), ""
	}
	return "", st.reviewOutcome()
}

// mayFinish refuses to end a run whose required review never happened.
func (a crew) mayFinish() error {
	changed, reviewed := a.reviews().visualChange(a.settings.Review.Contract)
	if changed && !reviewed && a.settings.Review.Required {
		return errUnreviewed
	}
	return nil
}

// learnFromRun runs after the turn ends: it asks brother (about a minute in
// the 2026-12-09 baseline), and the user already has the answer. Learn from
// surprises only: a missed expectation, an unverified change, or a long run.
// A clean short run has nothing to teach.
func (a crew) learnFromRun(ctx context.Context, calls int, unverified bool) {
	if a.memory.store == nil {
		return
	}
	a.judgeOutcome(ctx)
	surprise := len(a.misses) > 0 || unverified || calls >= 20
	if surprise && !a.watch.brotherDown() {
		if n := a.learn(ctx); n > 0 {
			a.emit(ctx, Event{Kind: KindInfo, Text: fmt.Sprintf("memory: stored %d lessons from this run", n)})
		}
	}
}
