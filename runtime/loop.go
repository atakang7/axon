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
	// A new user message moves the focus: the working set a checkpoint kept
	// for the previous request no longer raises the trigger.
	a.keptTokens = 0
	a.exploreFailed.Store(false)
	a.repeats.reset()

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
	if a.session.Turn == 1 && a.session.Title == "" {
		// Naming the session must not delay the first answer: use the cheap
		// title now and swap in the model's title when the step ends.
		a.session.Title = deriveTitle(userInput)
		if a.titleModel != nil {
			ch := make(chan string, 1)
			a.titleCh = ch
			// userInput is passed, not captured: it is reassigned below
			go func(in string) { ch <- a.deriveTitleWithModel(context.WithoutCancel(ctx), in) }(userInput)
		}
	}
	defer func() {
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
	}()
	userInput = a.injectMemory(ctx, userInput)
	images = append(images, namedImages(userInput, images)...)
	a.session.Append(Msg{Role: "user", Content: userInput, Images: images})
	if err := a.session.Save(); err != nil {
		return StepResult{}, fmt.Errorf("agent: save session: %w", err)
	}

	a.emit(ctx, Event{Kind: KindUserInput, Text: userInput})

	var calls []ToolCall
	var assistantText string
	a.nudge = ""
	a.turnNote = ""
	routed := false
	a.ideal = ""
	a.turnStart = time.Now()
	a.turnStep = 0
	verifyNotes, echoNotes, textCallNotes, reviewNotes, danglingNotes := 0, 0, 0, 0, 0
	driftAt := 0

	for iteration := 1; ; iteration++ {
		// Checked before the model call, not after, so the cap is a bound on
		// requests actually issued rather than one-past.
		if a.maxIterations > 0 && iteration > a.maxIterations {
			return a.reportAtLimit(ctx, calls)
		}
		// The model knows its budget before it runs out, so it can leave
		// the work in a state worth handing over.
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
		if !routed && a.routeDue() {
			routed = true
			a.turnNote = joinNotes(a.turnNote, a.routeNoteText())
		}

		turnCtx, cancel := context.WithCancel(ctx)
		cf := context.CancelFunc(cancel)
		a.turnCancel.Store(&cf)

		msg, err := a.chat(turnCtx, a.tools)
		a.nudge = ""
		a.turnNote = ""
		if err != nil {
			a.turnCancel.Store(nil)
			cancel()
			if errors.Is(err, context.Canceled) {
				return StepResult{Turn: a.session.Turn, ToolCalls: calls}, ErrInterrupted
			}
			return StepResult{Turn: a.session.Turn, ToolCalls: calls}, err
		}

		a.session.Append(*msg)
		if err := a.session.Save(); err != nil {
			a.emit(ctx, Event{Kind: KindError, Err: err, Text: "session not persisted"})
		}

		// A reply that copies a runtime card is neither an answer nor an
		// action: the model took the card for a way to work. Ask once more
		// with a note; a second copy ends the turn as it is.
		if len(msg.ToolCalls) == 0 && looksLikeCardEcho(msg.Content) && echoNotes == 0 {
			echoNotes++
			a.turnNote = cardEchoNote
			a.turnCancel.Store(nil)
			cancel()
			a.emit(ctx, Event{Kind: KindInfo, Text: "the model copied a runtime note instead of acting; asking it to use the tools"})
			continue
		}

		// A tool call written as text ran nothing; it is not an answer.
		if len(msg.ToolCalls) == 0 && textCallNotes < 2 && looksLikeTextToolCall(msg.Content) {
			textCallNotes++
			a.turnNote = textCallNote
			a.turnCancel.Store(nil)
			cancel()
			a.emit(ctx, Event{Kind: KindInfo, Text: "the model wrote a tool call as text instead of calling it; asking it to use the tools"})
			continue
		}

		// A short lead-in ending with ":" and no tool calls meant to act next
		// (e.g. "Fixing both:") but dropped the tool call. Nudge once.
		if len(msg.ToolCalls) == 0 && danglingNotes == 0 && looksLikeDanglingIntent(msg.Content) {
			danglingNotes++
			a.turnNote = danglingIntentNote
			a.turnCancel.Store(nil)
			cancel()
			a.emit(ctx, Event{Kind: KindInfo, Text: "the model ended with a dangling ':' without calling a tool; nudging it to act or finish"})
			continue
		}

		if msg.Content != "" {
			assistantText = msg.Content
			a.emit(ctx, Event{Kind: KindAssistantEnd, Text: msg.Content})
		}

		if len(msg.ToolCalls) == 0 {
			// Work that passed its checks does not wait for a late answer unless
			// this is a visual/contract run (where passing a non-visual helper
			// test before brother locks the contract is only pre-brother prep).
			wait := a.session.verification().state != "verified" || a.session.reviewState().changed || a.visualRun() || strings.TrimSpace(a.settings.Review.Contract) != ""
			if a.delegatePending() {
				if res := a.delegateResult(ctx, true); res != "" {
					a.session.Append(Msg{Role: "user", Content: res})
					a.turnCancel.Store(nil)
					cancel()
					a.emit(ctx, Event{Kind: KindInfo, Text: "delegate_file landed; resuming"})
					continue
				}
			}
			if ans := a.brotherAnswer(ctx, wait); ans != "" {
				// Persist brother's answer in session history (not ephemeral turnNote,
				// which vanishes after one tool call and leaves the model thinking
				// brother never replied).
				a.session.Append(Msg{
					Role:    "user",
					Content: brotherArrivedNote + "; proceed using it (do not wait again):" + ans,
				})
				a.turnCancel.Store(nil)
				cancel()
				a.emit(ctx, Event{Kind: KindInfo, Text: "brother answered; resuming with brother's direction"})
				continue
			}
			// A turn that changed files ends after something checked them,
			// or after one note asking for that. Once per turn, so a change
			// that cannot be checked here cannot trap the turn.
			v := a.session.verification()
			if note := v.note(); note != "" && verifyNotes == 0 && !a.settings.Goals.DisableNudges {
				verifyNotes++
				a.turnNote = note
				a.turnCancel.Store(nil)
				cancel()
				a.emit(ctx, Event{Kind: KindInfo, Text: "change not checked yet (" + v.state + "); asking for a check"})
				continue
			}
			if st, hasBrother := a.session.reviewState(), a.brotherTool() != ""; a.hasCouncil() && !a.settings.Goals.DisableNudges {
				if a.councilCount() >= a.councilBudget() {
					// Council budget is spent (agent.go refuses further council
					// calls); don't bounce the model for a council call it cannot make.
					st.judged, st.judgePass = true, true
				}
				if !st.done(hasBrother) {
					if reviewNotes < max(a.reviewLimit(), reviewRounds) {
						reviewNotes++
						a.turnNote = st.nextReviewNote(a.settings.Review.Contract, hasBrother)
						a.turnCancel.Store(nil)
						cancel()
						a.emit(ctx, Event{Kind: KindInfo, Text: "visual change not done yet (judges or taste); sending it back for review"})
						continue
					}
					outcome := st.reviewOutcome()
					assistantText = strings.TrimSpace(assistantText + "\n\n[" + outcome + "]")
					a.emit(ctx, Event{Kind: KindInfo, Text: outcome})
				}
			}
			if changed, reviewed := a.session.visualChange(a.settings.Review.Contract); changed && !reviewed && a.settings.Review.Required {
				a.turnCancel.Store(nil)
				cancel()
				return StepResult{Assistant: assistantText, Turn: a.session.Turn}, errUnreviewed
			}
			if v.wrote && v.state != "verified" {
				a.emit(ctx, Event{Kind: KindInfo, Text: "turn ended with the change " + v.state})
			}
			a.turnCancel.Store(nil)
			cancel()
			a.misses = a.watch.misses()
			if len(a.misses) > 0 {
				a.emit(ctx, Event{Kind: KindInfo, Text: "expectations missed: " + strings.Join(a.misses, " | ")})
			}
			a.emit(ctx, Event{Kind: KindTurnEnd})
			// Learn after the turn ends: it asks brother (about a minute in
			// the 2026-12-09 baseline), and the user already has the answer.
			// Learn from surprises only: a missed expectation, an unverified
			// change, or a long run. A clean short run has nothing to teach
			// and the lesson call costs about a minute of brother.
			if a.memory != nil {
				a.judgeOutcome(ctx)
				surprise := len(a.misses) > 0 || (v.wrote && v.state != "verified") || len(calls) >= 20
				if surprise && !a.watch.brotherDown() {
					if n := a.learn(ctx); n > 0 {
						a.emit(ctx, Event{Kind: KindInfo, Text: fmt.Sprintf("memory: stored %d lessons from this run", n)})
					}
				}
			}
			return StepResult{
				Assistant: assistantText,
				ToolCalls: calls,
				Turn:      a.session.Turn,
			}, nil
		}

		// Consecutive read-only calls run concurrently; see toolGroups.
		// When a reply batches multiple writes/edits, defer afterWrite checks
		// until the final write in the reply so cross-file edits don't fail
		// mid-batch or run N-1 redundant builds.
		groups := toolGroups(msg.ToolCalls)
		lastWriteGroup := -1
		for gi, g := range groups {
			for _, tc := range g {
				if tc.Function.Name == toolEdit || tc.Function.Name == toolWrite {
					lastWriteGroup = gi
				}
			}
		}
		for gi, group := range groups {
			if turnCtx.Err() != nil {
				break
			}

			for _, tc := range group {
				calls = append(calls, tc)
				a.emit(ctx, Event{Kind: KindToolCall, Tool: &ToolEvent{
					ID: tc.ID, Name: tc.Function.Name, Args: json.RawMessage(tc.Function.Arguments),
				}})
			}

			gctx := turnCtx
			if gi < lastWriteGroup {
				gctx = withDeferCheck(turnCtx)
			}
			// Results that arrive together are saved together, before any is shown.
			results := a.runToolGroup(gctx, group)
			blockIDs := make([]string, len(results))
			for i := range results {
				results[i] = a.dedupRead(results[i])
				a.session.Append(results[i])
				last := &a.session.Messages[len(a.session.Messages)-1]
				if blockIDs[i] = last.ID; last.ID != "" {
					last.Content = "[#" + last.ID + "]\n" + results[i].Content
				}
			}
			if err := a.session.Save(); err != nil {
				a.emit(ctx, Event{Kind: KindError, Err: err, Text: "session not persisted"})
			}
			for i, result := range results {
				tc, blockID := group[i], blockIDs[i]
				a.emit(ctx, Event{Kind: KindToolResult, Tool: &ToolEvent{
					ID: tc.ID, Name: tc.Function.Name, Result: result.Content, BlockID: blockID,
				}})
				if a.settings.Review.Required && isCouncilTool(tc.Function.Name) && councilUnanswered(result) {
					a.turnCancel.Store(nil)
					cancel()
					a.emit(ctx, Event{Kind: KindTurnEnd})
					return StepResult{Assistant: assistantText, ToolCalls: calls, Turn: a.session.Turn}, errReviewerDown("council answered nothing")
				}
			}
		}

		if turnCtx.Err() == nil {
			if res := a.delegateResult(turnCtx, false); res != "" {
				a.session.Append(Msg{Role: "user", Content: res})
				a.emit(ctx, Event{Kind: KindInfo, Text: "delegate_file landed"})
			}
		}

		if turnCtx.Err() == nil {
			if note := a.driftCheck(turnCtx, &driftAt); note != "" {
				a.turnNote = note
				a.emit(ctx, Event{Kind: KindInfo, Text: oneLine(note, 300)})
			}
		}

		a.turnCancel.Store(nil)
		interrupted := turnCtx.Err() != nil
		cancel()

		if interrupted {
			a.emit(ctx, Event{Kind: KindTurnEnd})
			return StepResult{
				Assistant: assistantText,
				ToolCalls: calls,
				Turn:      a.session.Turn,
			}, ErrInterrupted
		}
	}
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
	turnCtx, cancel := context.WithCancel(ctx)
	cf := context.CancelFunc(cancel)
	a.turnCancel.Store(&cf)
	a.turnNote = limitNote
	msg, err := a.chat(turnCtx, a.tools)
	a.turnNote = ""
	a.turnCancel.Store(nil)
	cancel()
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
	if err := a.session.Save(); err != nil {
		a.emit(ctx, Event{Kind: KindError, Err: err, Text: "session not persisted"})
	}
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
