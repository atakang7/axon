package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// crew is the workflow around the turn loop: the brother who sets the
// direction, the council that judges the result, the background writer behind
// delegate_file, and what a finished run teaches. The loop and the tool
// executor know only the hooks in this file, called in the order they appear
// here; which reviewer exists and what it is asked stays behind them.
type crew struct {
	*Agent
	*crewState
}

// crewState is what the workflow remembers between hooks. All of it belongs
// to one run: startRun begins it afresh.
type crewState struct {
	watch     runWatch // expectations for the current run; see expect.go
	brotherMu sync.Mutex
	brother   *pendingBrother // the run's spec call, answered in the background
	run       runSpend        // spend at the start of the run; see brother.go
	misses    []string
	ideal     string // pinned ideal from brother's last ideal check

	routed      bool // the delegate route was already suggested
	driftAt     int  // writes at the last ideal check
	reviewNotes int  // times the turn was sent back for review
}

func (a *Agent) crew() crew { return crew{Agent: a, crewState: &a.crewState} }

// startRun forgets the previous request.
func (a crew) startRun() {
	a.watch.reset()
	a.resetBrother()
	a.markRunStart()
	a.ideal = ""
	a.routed, a.driftAt, a.reviewNotes = false, 0, 0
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

// prepareCall adds to a call's arguments what its reviewer needs: the
// contract, the fresh screenshots, the run so far.
func (a crew) prepareCall(t Tool, input json.RawMessage) json.RawMessage {
	return a.routeBrother(t.Name, a.routeCouncil(t.Name, a.attachContract(t.Name, input)))
}

// settleCall answers a reviewer call that must not run now: over budget,
// down, busy, or already answering in the background.
func (a crew) settleCall(ctx context.Context, t Tool, tc ToolCall, input json.RawMessage) (Msg, bool) {
	if isCouncilTool(t.Name) && a.councilCount() >= a.councilBudget() {
		return toolFailure(tc, fmt.Sprintf("council budget reached (%d reviews this run). Decide from what they already said, run the tests, and finish.", a.councilBudget())), true
	}
	if isBrotherTool(t.Name) {
		return a.settleBrother(ctx, t, tc, input)
	}
	return Msg{}, false
}

// sentImage reports whether a call's reviewer was shown an image.
func (a crew) sentImage(name string, input json.RawMessage) bool {
	var args map[string]any
	return isCouncilTool(name) && json.Unmarshal(input, &args) == nil && sentImage(args)
}

// callDone measures a finished call against what was expected of it.
func (a crew) callDone(name string, input json.RawMessage, out string, failed bool, took time.Duration) {
	a.watch.observe(name, input, out, failed, took)
}

// adviceAfter is what to add to a result: the next step it calls for, and an
// answer that arrived meanwhile.
func (a crew) adviceAfter(ctx context.Context, name string, input json.RawMessage, out string) string {
	return a.resultNudge(name, input, out) + a.watch.liveNote() + a.arrived(ctx)
}

// arrived is brother's background answer if it came in, without waiting.
func (a crew) arrived(ctx context.Context) string { return a.brotherAnswer(ctx, false) }

// checkResult fails the run when a reviewer it requires answered nothing.
func (a crew) checkResult(name string, result Msg) error {
	if a.settings.Review.Required && isCouncilTool(name) && councilUnanswered(result) {
		return errReviewerDown("council answered nothing")
	}
	return nil
}

// batchLanded adds a background write that finished during the batch.
func (a crew) batchLanded(ctx, callCtx context.Context) {
	if res := a.delegateResult(callCtx, false); res != "" {
		a.session.Append(Msg{Role: "user", Content: res})
		a.emit(ctx, Event{Kind: KindInfo, Text: "delegate_file landed"})
	}
}

// batchNote is the direction to follow after this batch, or "".
func (a crew) batchNote(callCtx context.Context) string {
	return a.driftCheck(callCtx, &a.driftAt)
}

// resumeWithHelp continues the turn when a delegate or brother it was waiting
// for has answered. The answer goes into the session history, not into the
// ephemeral turnNote, which vanishes after one tool call and leaves the model
// thinking it never came.
func (a crew) resumeWithHelp(ctx context.Context) bool {
	if a.delegatePending() {
		if res := a.delegateResult(ctx, true); res != "" {
			a.session.Append(Msg{Role: "user", Content: res})
			a.emit(ctx, Event{Kind: KindInfo, Text: "delegate_file landed; resuming"})
			return true
		}
	}
	// Work that passed its checks does not wait for a late answer unless this
	// is a visual/contract run (where passing a non-visual helper test before
	// brother locks the contract is only pre-brother prep).
	wait := a.session.verification().state != "verified" || a.reviews().reviewState().changed ||
		a.visualRun() || strings.TrimSpace(a.settings.Review.Contract) != ""
	ans := a.brotherAnswer(ctx, wait)
	if ans == "" {
		return false
	}
	a.session.Append(Msg{
		Role:    "user",
		Content: brotherArrivedNote + "; proceed using it (do not wait again):" + ans,
	})
	a.emit(ctx, Event{Kind: KindInfo, Text: "brother answered; resuming with brother's direction"})
	return true
}

// reviewBeforeDone sends a visual change back (note) until its reviewers
// passed it or the rounds are spent; then outcome says how the review ended.
// Both are empty when nothing is left to review.
func (a crew) reviewBeforeDone() (note, outcome string) {
	if !a.hasCouncil() || a.settings.Goals.DisableNudges {
		return "", ""
	}
	st, hasBrother := a.reviews().reviewState(), a.brotherTool() != ""
	if a.councilCount() >= a.councilBudget() {
		// The council budget is spent, so settleCall refuses further council
		// calls; don't bounce the model for a call it cannot make.
		st.judged, st.judgePass = true, true
	}
	if st.done(hasBrother) {
		return "", ""
	}
	if a.reviewNotes < max(a.reviewLimit(), reviewRounds) {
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

// endRun reports the expectations the run missed.
func (a crew) endRun(ctx context.Context) {
	a.misses = a.watch.misses()
	if len(a.misses) > 0 {
		a.emit(ctx, Event{Kind: KindInfo, Text: "expectations missed: " + strings.Join(a.misses, " | ")})
	}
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
