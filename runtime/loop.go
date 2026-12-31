package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Step submits one user message and drives the loop until the
// assistant emits text with no further tool calls.
func (a *Agent) Step(ctx context.Context, userInput string) (StepResult, error) {
	return a.StepWithImages(ctx, userInput, nil)
}

// StepWithImages is Step with image files attached to the user message.
func (a *Agent) StepWithImages(ctx context.Context, userInput string, images []string) (StepResult, error) {
	if userInput == "" {
		return StepResult{}, fmt.Errorf("agent: empty input")
	}
	a.resetFocus()
	if err := a.reviewerReady(ctx); err != nil {
		return StepResult{}, err
	}

	a.session.Turn++
	a.noteTelemetryStepStart(userInput)
	defer func() { a.noteTelemetryStepEnd("") }()
	a.emit(ctx, Event{Kind: KindTurnStart})
	a.watch.reset()
	a.resetBrother()
	a.markRunStart()
	a.nameSession(ctx, userInput)
	defer a.adoptModelTitle()

	userInput = a.injectMemory(ctx, userInput)
	images = append(images, namedImages(userInput, images)...)
	a.session.Append(Msg{Role: "user", Content: userInput, Images: images})
	if err := a.session.Save(); err != nil {
		return StepResult{}, fmt.Errorf("agent: save session: %w", err)
	}
	a.emit(ctx, Event{Kind: KindUserInput, Text: userInput})

	a.nudge = ""
	a.turnNote = ""
	a.ideal = ""
	a.turnStart = time.Now()
	a.turnStep = 0

	t := turn{a: a}
	for iteration := 1; ; iteration++ {
		// Checked before the model call, not after, so the cap is a bound on
		// requests actually issued rather than one-past.
		if a.maxIterations > 0 && iteration > a.maxIterations {
			return a.reportAtLimit(ctx, t.calls)
		}
		t.noteBeforeCall(iteration)
		if res, done, err := t.iterate(ctx); done {
			return res, err
		}
	}
}

// resetFocus drops what belonged to the previous request: the working set a
// checkpoint kept for it no longer raises the trigger.
func (a *Agent) resetFocus() {
	a.keptTokens = 0
	a.exploreFailed.Store(false)
	a.repeats.reset()
}

// nameSession titles a new session. Naming must not delay the first answer:
// the cheap title is used now and adoptModelTitle swaps in the model's when
// the step ends.
func (a *Agent) nameSession(ctx context.Context, userInput string) {
	if a.session.Turn != 1 || a.session.Title != "" {
		return
	}
	a.session.Title = deriveTitle(userInput)
	if a.titleModel != nil {
		ch := make(chan string, 1)
		a.titleCh = ch
		go func() { ch <- a.deriveTitleWithModel(context.WithoutCancel(ctx), userInput) }()
	}
}

func (a *Agent) adoptModelTitle() {
	if a.titleCh == nil {
		return
	}
	select {
	case t := <-a.titleCh:
		a.titleCh = nil
		if t != "" && t != a.session.Title {
			a.session.Title = t
			_ = a.session.Save()
		}
	default:
	}
}

// saveSession persists the session mid-turn; a failure is shown, and the turn
// goes on.
func (a *Agent) saveSession(ctx context.Context) {
	if err := a.session.Save(); err != nil {
		a.emit(ctx, Event{Kind: KindError, Err: err, Text: "session not persisted"})
	}
}

// interruptible returns a context Interrupt cancels, and the function that
// ends it.
func (a *Agent) interruptible(ctx context.Context) (context.Context, func()) {
	callCtx, cancel := context.WithCancel(ctx)
	a.turnCancel.Store(&cancel)
	return callCtx, func() {
		a.turnCancel.Store(nil)
		cancel()
	}
}

// turn is one user request in progress: what it has done so far, and how
// often each kind of note already sent the model back to work.
type turn struct {
	a       *Agent
	calls   []ToolCall
	text    string // the last thing the assistant said
	routed  bool
	driftAt int

	echoNotes, textCallNotes, danglingNotes, verifyNotes, reviewNotes int
}

func (t *turn) result() StepResult {
	return StepResult{Assistant: t.text, ToolCalls: t.calls, Turn: t.a.session.Turn}
}

// noteBeforeCall adds what the model should know before this model call.
func (t *turn) noteBeforeCall(iteration int) {
	a := t.a
	// The model knows its budget before it runs out, so it can leave the work
	// in a state worth handing over.
	if left := a.maxIterations - iteration + 1; a.maxIterations > 0 && left <= budgetWarnCalls {
		note := fmt.Sprintf(budgetNote, left)
		if a.turnNote != "" {
			note = a.turnNote + "\n\n" + note
		}
		a.turnNote = note
	}
	// The route is chosen once the files are read, so that is when it is
	// said: in the system prompt alone the model started drafting RFC code
	// itself in half the runs, and beside the request it outranked it.
	if !t.routed && a.routeDue() {
		t.routed = true
		a.turnNote = joinNotes(a.turnNote, a.routeNoteText())
	}
}

// iterate makes one model call and acts on the reply. done means the turn is
// over, with res and err as its outcome.
func (t *turn) iterate(ctx context.Context) (res StepResult, done bool, err error) {
	a := t.a
	callCtx, end := a.interruptible(ctx)
	defer end()

	msg, err := a.chat(callCtx, a.tools)
	a.nudge = ""
	a.turnNote = ""
	if err != nil {
		if errors.Is(err, context.Canceled) {
			err = ErrInterrupted
		}
		return StepResult{Turn: a.session.Turn, ToolCalls: t.calls}, true, err
	}
	a.session.Append(*msg)
	a.saveSession(ctx)

	acting := len(msg.ToolCalls) > 0
	if !acting && t.rejectNonAnswer(ctx, msg.Content) {
		return StepResult{}, false, nil
	}
	if msg.Content != "" {
		t.text = msg.Content
		a.emit(ctx, Event{Kind: KindAssistantEnd, Text: msg.Content})
	}
	if acting {
		return t.act(ctx, callCtx, msg.ToolCalls)
	}

	if t.resumeWithHelp(ctx) || t.askForCheck(ctx) || t.askForReview(ctx) {
		return StepResult{}, false, nil
	}
	end()
	return t.finish(ctx)
}

// sendBack puts note beside the next model call and tells the user why the
// turn goes on.
func (t *turn) sendBack(ctx context.Context, note, why string) {
	t.a.turnNote = note
	t.a.emit(ctx, Event{Kind: KindInfo, Text: why})
}

// rejectNonAnswer sends back a reply without tool calls that is no answer
// either. Each kind is bounded, so a model that insists ends the turn as it is.
func (t *turn) rejectNonAnswer(ctx context.Context, content string) bool {
	switch {
	case t.echoNotes == 0 && looksLikeCardEcho(content):
		// The model took a runtime card for a way to work.
		t.echoNotes++
		t.sendBack(ctx, cardEchoNote, "the model copied a runtime note instead of acting; asking it to use the tools")
	case t.textCallNotes < 2 && looksLikeTextToolCall(content):
		// A tool call written as text ran nothing.
		t.textCallNotes++
		t.sendBack(ctx, textCallNote, "the model wrote a tool call as text instead of calling it; asking it to use the tools")
	case t.danglingNotes == 0 && looksLikeDanglingIntent(content):
		// A short lead-in ending with ":" (e.g. "Fixing both:") meant to act
		// next but dropped the tool call.
		t.danglingNotes++
		t.sendBack(ctx, danglingIntentNote, "the model ended with a dangling ':' without calling a tool; nudging it to act or finish")
	default:
		return false
	}
	return true
}

// resumeWithHelp continues the turn when a delegate or brother it was waiting
// for has answered. The answer goes into the session history, not into the
// ephemeral turnNote, which vanishes after one tool call and leaves the model
// thinking it never came.
func (t *turn) resumeWithHelp(ctx context.Context) bool {
	a := t.a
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
	wait := a.session.verification().state != "verified" || a.session.reviewState().changed ||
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

// askForCheck sends back a turn that changed files nothing has checked. Once
// per turn, so a change that cannot be checked here cannot trap the turn.
func (t *turn) askForCheck(ctx context.Context) bool {
	if t.verifyNotes > 0 || t.a.settings.Goals.DisableNudges {
		return false
	}
	v := t.a.session.verification()
	note := v.note()
	if note == "" {
		return false
	}
	t.verifyNotes++
	t.sendBack(ctx, note, "change not checked yet ("+v.state+"); asking for a check")
	return true
}

// askForReview sends a visual change back until its reviewers passed it or
// the rounds are spent; then the outcome is added to the answer.
func (t *turn) askForReview(ctx context.Context) bool {
	a := t.a
	if !a.hasCouncil() || a.settings.Goals.DisableNudges {
		return false
	}
	st, hasBrother := a.session.reviewState(), a.brotherTool() != ""
	if a.councilCount() >= a.councilBudget() {
		// Council budget is spent (agent.go refuses further council calls);
		// don't bounce the model for a council call it cannot make.
		st.judged, st.judgePass = true, true
	}
	if st.done(hasBrother) {
		return false
	}
	if t.reviewNotes < max(a.reviewLimit(), reviewRounds) {
		t.reviewNotes++
		t.sendBack(ctx, st.nextReviewNote(a.settings.Review.Contract, hasBrother),
			"visual change not done yet (judges or taste); sending it back for review")
		return true
	}
	outcome := st.reviewOutcome()
	t.text = strings.TrimSpace(t.text + "\n\n[" + outcome + "]")
	a.emit(ctx, Event{Kind: KindInfo, Text: outcome})
	return false
}

// finish ends a turn whose last reply is the answer.
func (t *turn) finish(ctx context.Context) (StepResult, bool, error) {
	a := t.a
	if changed, reviewed := a.session.visualChange(a.settings.Review.Contract); changed && !reviewed && a.settings.Review.Required {
		return StepResult{Assistant: t.text, Turn: a.session.Turn}, true, errUnreviewed
	}
	v := a.session.verification()
	unverified := v.wrote && v.state != "verified"
	if unverified {
		a.emit(ctx, Event{Kind: KindInfo, Text: "turn ended with the change " + v.state})
	}
	a.misses = a.watch.misses()
	if len(a.misses) > 0 {
		a.emit(ctx, Event{Kind: KindInfo, Text: "expectations missed: " + strings.Join(a.misses, " | ")})
	}
	a.emit(ctx, Event{Kind: KindTurnEnd})
	// Learn after the turn ends: it asks brother (about a minute in the
	// 2026-12-09 baseline), and the user already has the answer. Learn from
	// surprises only: a missed expectation, an unverified change, or a long
	// run. A clean short run has nothing to teach.
	if a.memory != nil {
		a.judgeOutcome(ctx)
		surprise := len(a.misses) > 0 || unverified || len(t.calls) >= 20
		if surprise && !a.watch.brotherDown() {
			if n := a.learn(ctx); n > 0 {
				a.emit(ctx, Event{Kind: KindInfo, Text: fmt.Sprintf("memory: stored %d lessons from this run", n)})
			}
		}
	}
	return t.result(), true, nil
}

// act runs the reply's tool calls. Consecutive read-only calls run
// concurrently; see toolGroups. callCtx is the interruptible one.
func (t *turn) act(ctx, callCtx context.Context, calls []ToolCall) (StepResult, bool, error) {
	a := t.a
	groups := toolGroups(calls)
	lastWrite := lastWriteGroup(groups)
	for i, group := range groups {
		if callCtx.Err() != nil {
			break
		}
		// When a reply batches several writes, only the last one runs the
		// after-write checks, so cross-file edits don't fail mid-batch or run
		// N-1 redundant builds.
		groupCtx := callCtx
		if i < lastWrite {
			groupCtx = withDeferCheck(callCtx)
		}
		if err := t.runGroup(ctx, groupCtx, group); err != nil {
			a.turnCancel.Store(nil)
			a.emit(ctx, Event{Kind: KindTurnEnd})
			return t.result(), true, err
		}
	}

	if callCtx.Err() == nil {
		if res := a.delegateResult(callCtx, false); res != "" {
			a.session.Append(Msg{Role: "user", Content: res})
			a.emit(ctx, Event{Kind: KindInfo, Text: "delegate_file landed"})
		}
	}
	if callCtx.Err() == nil {
		if note := a.driftCheck(callCtx, &t.driftAt); note != "" {
			t.sendBack(ctx, note, oneLine(note, 300))
		}
	}
	if callCtx.Err() != nil {
		a.turnCancel.Store(nil)
		a.emit(ctx, Event{Kind: KindTurnEnd})
		return t.result(), true, ErrInterrupted
	}
	return StepResult{}, false, nil
}

// lastWriteGroup is the index of the last group that edits files, or -1.
func lastWriteGroup(groups [][]ToolCall) int {
	for i := len(groups) - 1; i >= 0; i-- {
		for _, tc := range groups[i] {
			if tc.Function.Name == toolEdit || tc.Function.Name == toolWrite {
				return i
			}
		}
	}
	return -1
}

// runGroup runs one group of tool calls. Results that arrive together are
// saved together, before any is shown. It fails when a required reviewer
// answered nothing.
func (t *turn) runGroup(ctx, groupCtx context.Context, group []ToolCall) error {
	a := t.a
	for _, tc := range group {
		t.calls = append(t.calls, tc)
		a.emit(ctx, Event{Kind: KindToolCall, Tool: &ToolEvent{
			ID: tc.ID, Name: tc.Function.Name, Args: json.RawMessage(tc.Function.Arguments),
		}})
	}
	results := a.runToolGroup(groupCtx, group)
	blockIDs := make([]string, len(results))
	for i := range results {
		results[i] = a.dedupRead(results[i])
		a.session.Append(results[i])
		last := &a.session.Messages[len(a.session.Messages)-1]
		if blockIDs[i] = last.ID; last.ID != "" {
			last.Content = "[#" + last.ID + "]\n" + results[i].Content
		}
	}
	a.saveSession(ctx)
	for i, result := range results {
		tc := group[i]
		a.emit(ctx, Event{Kind: KindToolResult, Tool: &ToolEvent{
			ID: tc.ID, Name: tc.Function.Name, Result: result.Content, BlockID: blockIDs[i],
		}})
		if a.settings.Review.Required && isCouncilTool(tc.Function.Name) && councilUnanswered(result) {
			return errReviewerDown("council answered nothing")
		}
	}
	return nil
}

// Run drives the loop using input until it returns false or ctx is
// cancelled. Each line becomes one Step.
func (a *Agent) Run(ctx context.Context, input InputFunc) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line, ok := input()
		if !ok {
			return nil
		}

		if _, err := a.Step(ctx, line); err != nil {
			if errors.Is(err, ErrInterrupted) && ctx.Err() == nil {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
}

// budgetWarnCalls is how many model calls before the limit the model is told.
const budgetWarnCalls = 10

const budgetNote = "[runtime note: %d model calls left in this request.]"

const limitNote = "[runtime note: this request has reached its step limit; tools are off until the next request.]"

// reportAtLimit ends a request that reached its step limit with a report,
// not an error: one more call, told not to use tools. Calls it makes anyway
// are not run and not kept, so the log stays valid; without text, the
// runtime's own plan and check state are the report.
func (a *Agent) reportAtLimit(ctx context.Context, calls []ToolCall) (StepResult, error) {
	a.emit(ctx, Event{Kind: KindInfo, Text: fmt.Sprintf("step limit reached (%d model calls); asking for a report", a.maxIterations)})
	callCtx, end := a.interruptible(ctx)
	a.turnNote = limitNote
	msg, err := a.chat(callCtx, a.tools)
	a.turnNote = ""
	end()
	if errors.Is(err, context.Canceled) {
		return StepResult{Turn: a.session.Turn, ToolCalls: calls}, ErrInterrupted
	}
	text := ""
	if err == nil && msg != nil {
		text = msg.Content
	}
	if strings.TrimSpace(text) == "" {
		text = fmt.Sprintf("Stopped at the step limit (%d model calls) before the work was finished.", a.maxIterations)
		if st := a.session.stateBlock(); st != "" {
			text += "\n\n" + st
		}
	}
	a.session.Append(Msg{Role: "assistant", Content: text})
	a.saveSession(ctx)
	a.emit(ctx, Event{Kind: KindAssistantEnd, Text: text})
	a.emit(ctx, Event{Kind: KindTurnEnd})
	return StepResult{Assistant: text, ToolCalls: calls, Turn: a.session.Turn}, nil
}

// cardEchoNote answers a reply that copied a runtime card instead of acting.
const cardEchoNote = "[runtime note: your last reply copied a runtime summary instead of acting. Runtime notes describe work that already happened; writing one does nothing. To read, run or change anything, call the tools through the tool-calling API. If the request is already answered, answer in your own words.]"

const danglingIntentNote = "[runtime note: your last reply ended with ':' as if about to call a tool, but emitted no tool calls. Either emit the tool call(s) now or write your complete final summary.]"

func looksLikeDanglingIntent(s string) bool {
	t := strings.TrimSpace(s)
	return len(t) > 0 && len(t) < 260 && strings.HasSuffix(t, ":") && !strings.Contains(t, "```")
}
