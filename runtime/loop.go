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
	if a.tracer == nil {
		return a.step(ctx, userInput, images)
	}
	ctx, span := a.tracer.startTurn(ctx, userInput)
	if span != nil {
		a.setTraceActivity(span.span.TraceID)
	}
	res, err := a.step(ctx, userInput, images)
	if err != nil && !errors.Is(err, ErrInterrupted) {
		a.failActivity(err)
	}
	if res.Assistant != "" {
		span.set("gen_ai.output.messages", []any{otelMessage(Msg{Role: "assistant", Content: res.Assistant})})
	}
	span.end(err)
	return res, err
}

func (a *Agent) step(ctx context.Context, userInput string, images []string) (StepResult, error) {
	a.resetFocus()
	if _, err := a.fire(ctx, MomentEvent{Moment: momentRequestArrived, Input: userInput}); err != nil {
		return StepResult{}, err
	}

	a.session.Turn++
	a.stepActivity(true, userInput)
	defer a.stepActivity(false, userInput)
	a.emit(ctx, Event{Kind: KindTurnStart})
	a.watch.reset()
	a.nudge, a.turnNote = "", ""
	a.turnStart, a.turnStep = time.Now(), 0
	a.nudgeHits = nil
	a.nameSession(ctx, userInput)
	a.noteActivity()
	defer a.adoptModelTitle()

	started, _ := a.fire(ctx, MomentEvent{Moment: MomentTurnStarted, Input: userInput})
	a.tell(ctx, started.Why)
	a.turnNote = started.Note
	if started.Input != "" {
		userInput = started.Input
	}
	images = append(images, namedImages(userInput, images)...)
	a.session.Append(Msg{Role: "user", Content: userInput, Images: images})
	if err := a.session.Save(); err != nil {
		return StepResult{}, fmt.Errorf("agent: save session: %w", err)
	}
	a.emit(ctx, Event{Kind: KindUserInput, Text: userInput})

	t := turn{a: a}
	for iteration := 1; ; iteration++ {
		// Checked before the model call, not after, so the cap is a bound on
		// requests actually issued rather than one-past.
		if a.maxIterations > 0 && iteration > a.maxIterations {
			return a.reportAtLimit(ctx, t.calls)
		}
		t.noteBeforeCall(ctx, iteration)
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
			a.noteActivity()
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
	a.callCtx = callCtx
	return callCtx, func() {
		a.turnCancel.Store(nil)
		a.callCtx = nil
		cancel()
	}
}

// turn is one user request in progress: what it has done so far.
type turn struct {
	a     *Agent
	calls []ToolCall
	text  string // the last thing the assistant said
}

func (t *turn) result() StepResult {
	return StepResult{Assistant: t.text, ToolCalls: t.calls, Turn: t.a.session.Turn}
}

// noteBeforeCall adds what the model should know before this model call.
func (t *turn) noteBeforeCall(ctx context.Context, iteration int) {
	a := t.a
	// The model knows its budget before it runs out, so it can leave the work
	// in a state worth handing over.
	if left := a.maxIterations - iteration + 1; a.maxIterations > 0 && left <= budgetWarnCalls {
		if note := a.sayFor(MomentBudgetLow, map[string]string{"left": fmtInt(left)}); note != "" {
			if a.turnNote != "" {
				note = a.turnNote + "\n\n" + note
			}
			a.turnNote = note
		}
	}
	out, _ := a.fire(ctx, MomentEvent{Moment: MomentBeforeModelCall})
	a.tell(ctx, out.Why)
	a.turnNote = joinNotes(out.Note, a.turnNote)
}

// iterate makes one model call and acts on the reply. done means the turn is
// over, with res and err as its outcome.
func (t *turn) iterate(ctx context.Context) (res StepResult, done bool, err error) {
	a := t.a
	callCtx, end := a.interruptible(ctx)
	defer end()

	a.beginStep("model")
	msg, err := a.chat(callCtx, a.tools)
	a.endStep()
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

	out, _ := a.fire(ctx, MomentEvent{Moment: MomentAboutToFinish})
	a.tell(ctx, out.Why)
	if out.Outcome != "" {
		t.text = strings.TrimSpace(t.text + "\n\n[" + out.Outcome + "]")
	}
	if out.Note != "" || out.Again {
		a.turnNote = out.Note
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

// tell shows the user why a tool or nudge changed the course of the turn.
func (a *Agent) tell(ctx context.Context, why []string) {
	for _, text := range why {
		a.emit(ctx, Event{Kind: KindInfo, Text: text})
	}
}

// rejectNonAnswer notices non-answer moments and fires any matching nudge
// configured on the agent. An agent without nudges accepts the reply as-is.
func (t *turn) rejectNonAnswer(ctx context.Context, content string) bool {
	switch {
	case looksLikeCardEcho(content):
		if note := t.a.sayFor(MomentCopiedRuntimeNote, nil); note != "" {
			t.sendBack(ctx, note, "the model copied a runtime note instead of acting; asking it to use the tools")
			return true
		}
	case looksLikeTextToolCall(content):
		if note := t.a.sayFor(MomentTextToolCall, nil); note != "" {
			t.sendBack(ctx, note, "the model wrote a tool call as text instead of calling it; asking it to use the tools")
			return true
		}
	case looksLikeDanglingIntent(content):
		if note := t.a.sayFor(MomentDanglingColon, nil); note != "" {
			t.sendBack(ctx, note, "the model ended with a dangling ':' without calling a tool; nudging it to act or finish")
			return true
		}
	}
	return false
}

// finish ends a turn whose last reply is the answer.
func (t *turn) finish(ctx context.Context) (StepResult, bool, error) {
	a := t.a
	out, err := a.fire(ctx, MomentEvent{Moment: momentTurnEnding})
	if err != nil {
		return StepResult{Assistant: t.text, Turn: a.session.Turn}, true, err
	}
	a.tell(ctx, out.Why)
	if a.misses = a.watch.misses(); len(a.misses) > 0 {
		a.emit(ctx, Event{Kind: KindInfo, Text: "expectations missed: " + strings.Join(a.misses, " | ")})
	}
	a.emit(ctx, Event{Kind: KindTurnEnd})
	// The user has the answer; what listens here may take its time.
	ended, _ := a.fire(ctx, MomentEvent{Moment: momentTurnEnded, calls: len(t.calls)})
	a.tell(ctx, ended.Why)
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
		out, _ := a.fire(callCtx, MomentEvent{Moment: MomentAfterToolBatch})
		a.tell(ctx, out.Why)
		a.turnNote = joinNotes(a.turnNote, out.Note)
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
// saved together, before any is shown. It fails when a tool the request
// cannot go on without answered nothing.
func (t *turn) runGroup(ctx, groupCtx context.Context, group []ToolCall) error {
	a := t.a
	for _, tc := range group {
		t.calls = append(t.calls, tc)
		a.emit(ctx, Event{Kind: KindToolCall, Tool: &ToolEvent{
			ID: tc.ID, Name: tc.Function.Name, Args: json.RawMessage(tc.Function.Arguments),
		}})
	}
	stepNames := make([]string, 0, len(group))
	for _, tc := range group {
		stepNames = append(stepNames, tc.Function.Name)
	}
	a.beginStep(strings.Join(stepNames, ","))
	results := a.runToolGroup(groupCtx, group)
	a.endStep()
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
		if tool, _ := a.tool(tc.Function.Name); tool.gate != nil && tool.gate.check != nil {
			if err := tool.gate.check(result); err != nil {
				return err
			}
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

// budgetWarnCalls is how many model calls before the limit the budget-low
// moment fires.
const budgetWarnCalls = 10

// reportAtLimit ends a request that reached its step limit with a report,
// not an error: one more call, told not to use tools. Calls it makes anyway
// are not run and not kept, so the log stays valid; without text, the
// runtime's own plan and check state are the report.
func (a *Agent) reportAtLimit(ctx context.Context, calls []ToolCall) (StepResult, error) {
	a.emit(ctx, Event{Kind: KindInfo, Text: fmt.Sprintf("step limit reached (%d model calls); asking for a report", a.maxIterations)})
	callCtx, end := a.interruptible(ctx)
	limit, _ := a.fire(callCtx, MomentEvent{Moment: MomentStepLimitReached})
	a.turnNote = limit.Note
	if strings.TrimSpace(a.turnNote) == "" {
		a.turnNote = "Step limit reached. Do not call any more tools; give your final answer now."
	}
	a.beginStep("model")
	msg, err := a.chat(callCtx, a.tools)
	a.endStep()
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
		if st := a.session.progress(); st != "" {
			text += "\n\n" + st
		}
	}
	a.session.Append(Msg{Role: "assistant", Content: text})
	a.saveSession(ctx)
	a.emit(ctx, Event{Kind: KindAssistantEnd, Text: text})
	a.emit(ctx, Event{Kind: KindTurnEnd})
	return StepResult{Assistant: text, ToolCalls: calls, Turn: a.session.Turn}, nil
}

func looksLikeDanglingIntent(s string) bool {
	t := strings.TrimSpace(s)
	return len(t) > 0 && len(t) < 260 && strings.HasSuffix(t, ":") && !strings.Contains(t, "```")
}
