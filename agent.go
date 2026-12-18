package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type Agent struct {
	watch     runWatch // expectations for the current run; see expect.go
	brotherMu sync.Mutex
	brother   *pendingBrother // the run's spec call, answered in the background
	misses    []string

	memory        *MemoryStore // long-term memory track; nil when off or empty
	memoryProject string
	model         Model

	// titleCh delivers the model title computed off the critical path.
	titleCh chan string
	// repeats refuses a call that keeps returning the same result; see repeat.go.
	repeats repeatGuard
	// resultNote is appended to every tool result (Config.ResultNote).
	resultNote string
	tools      []Tool
	session    *Session

	// prunerModel decides checkpoints; nil means the main model does, which
	// is the default and the cheapest: its prefix is already cached.
	prunerModel Model

	// explorers answer explore calls, tried in turn: free models rate-limit
	// and fail often, so one failing hands the question to the next. Empty
	// means the tool is not offered. See ROLES.md.
	explorers   []Model
	exploreNext atomic.Uint32
	// exploreFailed is set when every explorer failed in this request, so
	// nothing steers the deciding model back to explore.
	exploreFailed atomic.Bool
	progressMu    sync.Mutex

	// keptTokens is what the last checkpoint of the current run kept. The
	// next forced checkpoint waits for growth beyond it; a new user message
	// resets it. See WORKING_CONTEXT.md.
	keptTokens int

	// lastRoute is the model route last announced, so a route that holds is
	// not announced again before every request.
	lastRoute string

	// usageMu guards the session's usage totals, which concurrent explore
	// calls add to.
	usageMu sync.Mutex
	run     runSpend // spend at the start of the current request; see ledger.go

	// Cancels the currently in-flight chat call; set by chat(), cleared after.
	turnCancel atomic.Pointer[context.CancelFunc]

	// Public event sink; nil discards events.
	onEvent func(ctx context.Context, e Event)

	// Agent's role text, used by Reset to rebuild system message.
	systemPrompt string

	// Caller-supplied tools, preserved by Reset across session wipes.
	customTools []Tool

	// Config.ExcludeBuiltins, kept so Reset rebinds the same tool set.
	excludeBuiltins []string

	// Background-process registry; per-agent so Close/Reset don't affect others.
	shells *BackgroundShells

	// Tool limits resolved at construction; let Reset rebind built-ins without re-reading env.
	limits Limits

	// MCP clients managed by this agent.
	mcpClients []*mcpClient

	// Settings this agent was constructed with, already defaulted.
	settings Settings

	// Optional model used to name the session from the first user message.
	// nil means deriveTitle's truncation is used instead.
	titleModel Model

	// Config.MaxIterations; zero means the loop is unbounded.
	maxIterations int

	// One-shot planning note for the next model request, set by the loop when
	// the agent is fetching context one item per round; see gather.go.
	nudge string

	// One-shot note appended as a user message to the next request, for when
	// the last message is the assistant's own answer; see goalTurnNote.
	turnNote     string
	ideal        string    // pinned ideal from brother's last ideal check, this run
	runawayCount int       // runaway reasoning cuts in the current run; steps down effort after repeated spirals
	turnStart    time.Time // wall-clock start of the current Step
	turnStep     int       // 1-based LLM call count in the current Step
}

// SetModel changes the model this agent talks to.
func (a *Agent) SetModel(m Model) {
	a.model = m
}

// SetPrunerModel changes the model that decides checkpoints. nil hands the
// decision back to the main model.
func (a *Agent) SetPrunerModel(m Model) {
	a.prunerModel = m
}

// SetPruneMode changes when checkpoints fire, mid-session. An invalid mode is
// ignored rather than applied; Load rejects one from a config file outright.
func (a *Agent) SetPruneMode(mode PruneMode) {
	if !mode.Valid() {
		return
	}
	a.settings.Pruner.Mode = mode
}

// SetContextLimit changes the request budget mid-session: 0 means no ceiling,
// a positive number is the ceiling in estimated input tokens. A negative value
// is ignored, as it is in a config file.
//
// The governor reads the limit on every request, so the next one obeys the new
// value with no restart.
func (a *Agent) SetContextLimit(tokens int) {
	if tokens < 0 {
		return
	}
	a.settings.Model.ContextLimit = &tokens
}

// SetExplorerModel changes the model behind the explore tool. nil removes the
// tool. The tool list is part of every request's cached prefix, so this costs
// one cache miss; it is a user action, not something the loop does.
func (a *Agent) SetExplorerModel(m Model) {
	if m == nil {
		a.SetExplorerModels()
		return
	}
	a.SetExplorerModels(m)
}

// SetExplorerModels sets the explorer pool, tried in turn. None removes the
// explore tool.
func (a *Agent) SetExplorerModels(models ...Model) {
	a.explorers = nil
	for _, m := range models {
		if m != nil {
			a.explorers = append(a.explorers, m)
		}
	}
	a.rebindTools()
}

// Interrupt cancels the in-flight chat call, or false if no turn is active.
func (a *Agent) Interrupt() bool {
	cf := a.turnCancel.Load()
	if cf == nil {
		return false
	}
	(*cf)()
	return true
}

func (a *Agent) initSessionMessages() {
	a.session.ensure()
	sys := Msg{Role: "system", Content: buildSystemPrompt(a.systemPrompt, a.tools)}
	if c, ok := a.model.(*Client); ok {
		sys.Content += "\n\n" + c.selfCard()
	}
	if brief := workspaceBrief(a.session.Dir()); brief != "" {
		sys.Content += "\n\n" + brief
	}

	// SwitchSession loads the full conversation from disk before calling
	// here; resetting the slice would throw that history away and the model
	// would see a fresh session. Rebuild the leading system message in place
	// and keep everything after it.
	//
	// Reset() calls here after wiping the session itself, so there is no
	// tail to preserve in that case.
	if len(a.session.Messages) == 0 {
		a.session.Messages = []Msg{sys}
		return
	}
	a.session.Messages[0] = sys
}

// maxReasoningChars bounds how much uninterrupted thinking a single call may
// stream before producing any text or tool call. Models in high-effort mode
// sometimes spiral into hand-computing math or drafting whole files in
// thinking; cutting the spiral and nudging once saves minutes per turn.
var maxReasoningChars = 4500

const runawayReasoningNote = "[runtime note: your previous thinking exceeded 4,500 characters without calling a tool or answering. NEVER draft code, tests, or math in thinking — act now: call delegate_file or brother if the logic is dense, or write/edit files directly.]"

func (a *Agent) chat(ctx context.Context, tools []Tool) (*Msg, error) {
	if err := a.ensureContextBudget(ctx, tools); err != nil {
		return nil, err
	}
	a.turnStep++
	baseNote := joinNotes(a.idealNote(), a.clockNote(), a.turnNote)
	for attempt := 0; attempt < 3; attempt++ {
		note := baseNote
		effortOverride := ""
		switch {
		case attempt >= 2:
			note = joinNotes(baseNote, runawayReasoningNote)
			effortOverride = "none"
		case attempt == 1:
			note = joinNotes(baseNote, runawayReasoningNote)
			if strings.EqualFold(a.settings.Model.ReasoningEffort, "low") {
				effortOverride = "none"
			} else {
				effortOverride = "low"
			}
		case a.runawayCount >= 3:
			if strings.EqualFold(a.settings.Model.ReasoningEffort, "low") {
				effortOverride = "none"
			} else {
				effortOverride = "low"
			}
		case a.runawayCount >= 2:
			effortOverride = "medium"
		}
		callCtx, cancelCall := context.WithCancel(ctx)
		reasonChars := 0
		gotOutput := false
		runaway := false

		a.emit(ctx, Event{Kind: KindAPICall})
		msg, err := a.complete(callCtx, a.model, Request{
			Messages:        withTurnNote(withNudge(a.session.ContextMessages(a.settings.Pruner.ContextWindow()), a.nudge), note),
			Tools:           toolSpecs(tools),
			ReasoningEffort: effortOverride,
			CacheKey:        a.session.ID,
			Stream: Stream{
				Route: func(model, reason string) {
					// Said once while it holds, not before every request.
					if route := model + " (" + reason + ")"; route != a.lastRoute {
						a.lastRoute = route
						a.emit(ctx, Event{Kind: KindInfo, Text: "model route: " + route})
					}
				},
				Token: func(t string) {
					gotOutput = true
					a.emit(ctx, Event{Kind: KindToken, Text: t})
				},
				Reasoning: func(t string) {
					reasonChars += len(t)
					a.emit(ctx, Event{Kind: KindReasoning, Text: t})
					if attempt < 2 && maxReasoningChars > 0 && !gotOutput && reasonChars > maxReasoningChars && !runaway {
						runaway = true
						cancelCall()
					}
				},
				ToolArgs: func(name, delta string) {
					gotOutput = true
					a.emit(ctx, Event{Kind: KindToolArgDelta, Tool: &ToolEvent{Name: name, ArgsDelta: delta}})
				},
			},
		}, a.recordUsage(ctx), false)
		cancelCall()

		if runaway && ctx.Err() == nil {
			a.runawayCount++
			a.emit(ctx, Event{Kind: KindInfo, Text: fmt.Sprintf("reasoning exceeded %d chars without acting; nudging model to act", maxReasoningChars)})
			continue
		}
		return msg, err
	}
	return nil, context.Canceled
}

// recordUsage returns the Stream hooks that add one request's usage to the
// session totals and report it. Main and checkpoint requests use it: both
// are the deciding model's own spend.
func (a *Agent) recordUsage(ctx context.Context) Stream {
	cached := 0
	return Stream{
		Cached: func(tokens int) { cached = tokens },
		Usage: func(prompt, completion int, cost float64) {
			a.usageMu.Lock()
			a.session.PromptTokens += prompt
			a.session.CompletionTokens += completion
			a.session.CachedTokens += cached
			a.session.Requests++
			a.session.Cost += cost
			a.usageMu.Unlock()
			a.emit(ctx, Event{Kind: KindUsage, Usage: &UsageInfo{PromptTokens: prompt, CompletionTokens: completion, CachedTokens: cached, Cost: cost}})
		},
	}
}

// complete sends req to m under the retry policy: transient failures and
// unusable replies are retried with backoff. usage supplies the Cached and
// Usage hooks; req's own hooks supply the rest. quiet suppresses events, for
// callers that run inside a concurrent tool call: the event sink is not
// required to be goroutine-safe.
func (a *Agent) complete(ctx context.Context, m Model, req Request, usage Stream, quiet bool) (*Msg, error) {
	return a.completeWith(ctx, m, req, usage, quiet, a.settings.Retry)
}

// completeWith is complete under its own retry policy.
func (a *Agent) completeWith(ctx context.Context, m Model, req Request, usage Stream, quiet bool, policy RetryConfig) (*Msg, error) {
	req.Stream.Cached, req.Stream.Usage = usage.Cached, usage.Usage
	emit := func(e Event) {
		if !quiet {
			a.emit(ctx, e)
		}
	}
	if policy.MaxAttempts < 1 {
		policy = DefaultSettings().Retry
	}

	var lastErr error
	unusable := 0
	baseMsgs := req.Messages

	for attempt := range policy.MaxAttempts {
		if attempt > 0 {
			backoff := backoffFor(attempt, policy.BackoffCap.Std())

			// A 429 with a Retry-After hint carries the server's own
			// estimate of how long the congestion will last. When that hint
			// exceeds our computed backoff, trust it — it knows its queue
			// better than we do. When it's shorter, our tripling policy is
			// already waiting longer than the server asked, which is fine:
			// the hint is a minimum, not a cap.
			if server := retryAfterHint(lastErr); server > backoff {
				backoff = server
				if cap := policy.BackoffCap.Std(); cap > 0 && backoff > cap {
					backoff = cap
				}
			}

			emit(Event{Kind: KindInfo, Text: fmt.Sprintf("retry %d/%d in %s", attempt+1, policy.MaxAttempts, backoff)})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff / retryWaitScale):
			}
		}

		msg, err := m.Complete(ctx, req)

		if err == nil {
			if reason := unusableReply(msg); reason != "" {
				unusable++
				// A reply that is only thinking ran out of output budget
				// before it answered: the same request fails the same way.
				// The retry gets twice the budget and a note to act. Seen
				// 2026-10-28 with MiMo: two identical retries, 860 s, and
				// a 15-minute task lost.
				limit := 1
				if msg != nil && strings.TrimSpace(msg.Reasoning) != "" {
					reason = "the model spent its whole reply thinking and gave no answer or tool call"
					req.Messages = withTurnNote(baseMsgs, onlyThoughtNote)
					req.MaxTokens = min(2*max(req.MaxTokens, a.settings.Model.MaxTokens, DefaultSettings().Model.MaxTokens), maxRetryTokens)
					limit = maxThinkingRetries
				}
				lastErr = errors.New(reason)
				emit(Event{Kind: KindError, Err: lastErr})
				if unusable > limit {
					return nil, lastErr
				}
				continue
			}
			return msg, nil
		}

		if ctx.Err() != nil {
			return nil, err
		}
		emit(Event{Kind: KindError, Err: err})
		lastErr = err
		if !a.retryable(err) {
			return nil, err
		}
	}

	return nil, lastErr
}

// maxThinkingRetries bounds retries of replies that were only thinking. An
// empty reply without thinking is retried once; one that thought until its
// budget ran out is retried with a larger budget, a few times at most.
const maxThinkingRetries = 3

// maxRetryTokens caps the output budget a retry after a thinking-only reply
// may grow to.
const maxRetryTokens = 64000

// onlyThoughtNote follows a reply that was all thinking. It is not saved.
const onlyThoughtNote = "[runtime note: your last reply was cut off while you were still thinking: it produced no answer and no tool call. Think briefly now, then act: call the tools for the next step, or answer. Do not draft code or file contents in your thinking: write them to files with a tool call.]"

// toolMarkupMarkers are fragments that appear only inside a model's native
// tool-call syntax. Providers are meant to parse that syntax into the
// tool_calls field and never show it to a client; some routes leak it as
// ordinary content instead.
//
// deepseek emits a DSML block, mistral [TOOL_CALLS], qwen and others a
// <tool_call> element. The list is fragments rather than whole tags because
// the leak is often a fragment — a block's closing tags with the opening ones
// already consumed.
var toolMarkupMarkers = []string{
	"DSML",
	"tool_calls",
	"tool▁calls",
	"tool_call",
	"function_call",
	"TOOL_CALLS",
}

// markupTag matches one angle-bracketed tag, including the full-width
// delimiters deepseek wraps its own in.
var markupTag = regexp.MustCompile(`<[^>]*>`)

// unusableReply names why a reply cannot be treated as an answer, or "" when
// it can. Both cases it catches mean the same thing to the turn loop: there is
// nothing here to act on and nothing here to show the user.
//
// The loop ends a turn when an assistant message carries no tool calls, so a
// provider that drops a tool call on the floor reads as "the model is done".
// Treating that as an answer is how the agent stops mid-task and prints raw
// template tokens as its reply.
func unusableReply(msg *Msg) string {
	if msg == nil {
		return "empty response from model"
	}
	if len(msg.ToolCalls) > 0 {
		return "" // it asked for a tool; whatever else it said does not matter
	}

	content := strings.TrimSpace(msg.Content)
	if content == "" {
		return "empty response from model"
	}
	if isOnlyToolMarkup(content) {
		return "provider returned unparsed tool-call markup instead of tool calls"
	}

	return ""
}

// isOnlyToolMarkup reports whether content is a provider's leaked tool-call
// block and nothing else.
//
// The test is deliberately narrow: the content must name a tool-call marker
// AND consist of nothing but tags. A model that merely writes about tool_calls
// in prose — explaining itself, quoting an error, documenting this very
// behaviour — leaves words behind once the tags are stripped, and keeps its
// answer.
func isOnlyToolMarkup(content string) bool {
	var named bool
	for _, marker := range toolMarkupMarkers {
		if strings.Contains(content, marker) {
			named = true
			break
		}
	}
	if !named {
		return false
	}

	return strings.TrimSpace(markupTag.ReplaceAllString(content, "")) == ""
}

func (a *Agent) runTool(ctx context.Context, tc ToolCall) Msg {
	return a.runToolGroup(ctx, []ToolCall{tc})[0]
}

func (a *Agent) hasTool(name string) bool {
	for _, t := range a.tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// execTool runs one call without emitting events, so it is safe to call from
// several goroutines at once. A tool error comes back both as the failed
// result the model sees and as err for the caller to report.
func (a *Agent) execTool(ctx context.Context, tc ToolCall) (Msg, error) {
	for _, t := range a.tools {
		if t.Name != tc.Function.Name {
			continue
		}

		input := coerceArgs(t.Schema, json.RawMessage(tc.Function.Arguments))
		if msg := a.contractBlock(tc.Function.Name, input); msg != "" {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: msg, ToolFailed: true}, nil
		}
		if msg := a.stopBlock(tc.Function.Name); msg != "" {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: msg, ToolFailed: true}, nil
		}
		if msg := a.teamBlock(tc.Function.Name, input); msg != "" {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: msg, ToolFailed: true}, nil
		}
		origInput := input
		input = a.attachContract(tc.Function.Name, input)
		routed := a.routeCouncil(tc.Function.Name, input)
		if string(routed) != string(origInput) && a.session != nil {
			// Persist auto-attached screenshot artifacts on the recorded tool call
			// so team_gate and reviewState recognize that the screenshot was sent.
			for i := len(a.session.Messages) - 1; i >= 0; i-- {
				if a.session.Messages[i].Role == "assistant" {
					for j := range a.session.Messages[i].ToolCalls {
						if a.session.Messages[i].ToolCalls[j].ID == tc.ID {
							a.session.Messages[i].ToolCalls[j].Function.Arguments = string(routed)
							break
						}
					}
					break
				}
			}
		}
		input = a.routeBrother(tc.Function.Name, routed)
		if msg := sleepBlock(tc.Function.Name, input); msg != "" {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: msg, ToolFailed: true}, nil
		}
		if msg := a.settledBlock(tc.Function.Name, input); msg != "" {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: msg, ToolFailed: true}, nil
		}
		if msg := a.browserShellBlock(tc.Function.Name, input); msg != "" {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: msg, ToolFailed: true}, nil
		}
		if tc.Function.Name == "screenshot" && !a.hasBrother() && !a.hasCouncil() && a.cleanShotCount() >= 4 {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: "screenshot budget reached (4 clean verified screenshots with 0 problems in this run). Deliver your concise final report now without further edits.", ToolFailed: true}, nil
		}
		if isCouncilTool(tc.Function.Name) && a.councilCount() >= a.councilBudget() {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: fmt.Sprintf("council budget reached (%d reviews this run). Decide from what they already said, run the tests, and finish.", a.councilBudget()), ToolFailed: true}, nil
		}
		if isBrotherTool(tc.Function.Name) && !strings.HasPrefix(tc.ID, "memory-") && a.watch.brotherDown() {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: "brother is down this run (it failed after its own retries). Do not call it again. Write the acceptance criteria yourself from the request and the memory above into todo_write, test each one, and finish.", ToolFailed: true}, nil
		}
		// new_chat: one independent job in a chat of its own (a workflow's item,
		// batch or session). It is neither the run's bar nor a follow-up, so it
		// is not backgrounded, never answered with another call's reply, and
		// not counted against the coding budget.
		freshChat := isBrotherTool(tc.Function.Name) && newChatCall(input)
		if isBrotherTool(tc.Function.Name) && !freshChat && !strings.HasPrefix(tc.ID, "memory-") && a.judgeCount(isBrotherTool) >= a.brotherBudget() {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: fmt.Sprintf("brother budget reached (%d answers this run). You already have the user's bar: apply it yourself, let the tests be the done-check, and finish.", a.brotherBudget()), ToolFailed: true}, nil
		}
		if msg := a.repeats.blocked(tc.Function.Name, tc.Function.Arguments); msg != "" {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: msg + a.resultNote, ToolFailed: true}, nil
		}
		a.noteBrowserURL(tc.Function.Name, input)
		if isBrotherTool(tc.Function.Name) && a.delegatePending() {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: "not sent: brother is busy writing your delegate_file in the background (one brother tab). Write the independent files now; ask brother after the delegate result lands." + a.resultNote, ToolFailed: true}, nil
		}
		if !freshChat && a.asyncBrother(tc.Function.Name, tc.ID) {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: a.startBrother(ctx, t, tc, input) + a.resultNote}, nil
		}
		if isBrotherTool(tc.Function.Name) && !freshChat && !strings.HasPrefix(tc.ID, "memory-") && !strings.HasPrefix(tc.ID, "ideal-") {
			if ans := a.brotherAnswer(ctx, true); ans != "" {
				return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: strings.TrimSpace(ans) + a.resultNote}, nil
			}
		}
		began := time.Now()
		out, err := t.Fn(a.toolContext(ctx, tc), input)
		obsOut := out
		if err != nil && obsOut == "" {
			obsOut = err.Error()
		}
		a.watch.observe(tc.Function.Name, input, obsOut, err != nil, time.Since(began))
		if err != nil {
			a.repeats.record(tc.Function.Name, tc.Function.Arguments, "error: "+err.Error())
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: err.Error() + a.brotherAnswer(ctx, false) + timeNote() + a.resultNote, ToolFailed: true}, err
		}
		if isWriteTool(tc.Function.Name) {
			// A file edit changes workspace state, so re-running tests or reads
			// after an edit must never be blocked as an identical repeat.
			a.repeats.reset()
		} else {
			a.repeats.record(tc.Function.Name, tc.Function.Arguments, out)
		}
		out, images := splitImageResult(out)
		shotNote := ""
		if tc.Function.Name == "screenshot" {
			if a.hasBrother() || a.hasCouncil() {
				if strings.Contains(out, `"problems":[]`) {
					shotNote = "\n[runtime note: screenshot saved with 0 runtime problems. Check it yourself first: did the fixes you were given land, and is anything plainly broken (blank or loading canvas, overlap, cut-off text, wrong framing)? Fix those yourself. Call brother (and council) with this PNG only when you believe it meets CONTRACT.md, or when you are stuck on a taste or direction call.]"
				} else if a.hasCouncil() && a.consecutiveBrokenShotCount()+1 >= 2 {
					shotNote = "\n[runtime note: 2+ consecutive screenshots reported runtime/WebGL errors without consulting council. Stop probing via headless Chrome — call council RIGHT NOW with the exact error and the relevant source file in artifacts so frontier reasoners diagnose the root cause immediately.]"
				} else {
					shotNote = "\n[runtime note: screenshot reported runtime/console problems — fix those errors first, then take a clean screenshot to send to council and brother.]"
				}
			} else if strings.Contains(out, `"problems":[]`) {
				low := strings.ToLower(out)
				evalBroken := strings.Contains(low, `"anynan":true`) || strings.Contains(low, `"ok":false`) || strings.Contains(low, `"pass":false`)
				if !evalBroken {
					n := a.runShotCount() + 1
					if n >= 4 {
						shotNote = fmt.Sprintf("\n[runtime note: screenshot #%d with 0 problems — visual polish budget spent. Do NOT make further cosmetic-only edits; fix any remaining functional bugs or deliver your concise final report now.]", n)
					} else if n < 3 {
						shotNote = "\n[runtime note: clean screenshot. Judge the attached image against CONTRACT.md like a strict art director before anything else: is the hero fully in view and framed, clear of text; does every part read as the real object (not a box or primitive); are materials and lighting convincing; is the layout unbroken on desktop and phone? Name every defect to yourself, then fix them all in ONE batched reply and re-screenshot. Stop only when nothing on that list is left.]"
					} else if n == 3 {
						shotNote = "\n[runtime note: screenshot #3 with 0 problems. If all functional requirements pass, stop polishing and deliver your concise final report now.]"
					}
				}
			}
		} else if tc.Function.Name == toolExec {
			if a.delegateDue(out) {
				shotNote = "\n[runtime note: your own edits have failed the check twice, so this logic is past your limit. Call delegate_file now for the file that holds it (or brother if the bug spans multiple files), with this failing output in notes. Do not try a third fix first.]"
			} else if a.hasCouncil() && strings.Contains(out, "exit_code:") && !strings.Contains(out, "exit_code: 0") && a.consecutiveBashFailCount()+1 >= 3 && a.councilCount() < a.councilBudget() {
				shotNote = "\n[runtime note: 3 consecutive test/command failures without consulting council. Stop guessing locally — call council RIGHT NOW with the exact failing error and the relevant source file in artifacts so frontier reasoners diagnose the root cause immediately.]"
			} else if n := a.consecutiveBashProbeCount() + 1; (n >= 3 && !a.session.verification().wrote) || (n >= 5 && n%3 == 2) {
				if a.hasCouncil() {
					shotNote = fmt.Sprintf("\n[runtime note: %d shell probes without advancing deliverables (no write_file/screenshot/council/brother). Stop probing — ask council for the exact fix if stuck, or call brother for research/spec and write the real deliverables now.]", n)
				} else {
					shotNote = fmt.Sprintf("\n[runtime note: %d shell probes without advancing deliverables (no write_file/screenshot). Stop probing and build/verify the remaining deliverables now.]", n)
				}
			} else if isShellFileRead(input) {
				shotNote = "\n[tip: use read_file(path, offset, limit) or grep/glob instead of bash for reading/searching files — instant and parallel, no cd needed.]"
			}
		} else if isWriteTool(tc.Function.Name) && tc.Function.Name != toolDelegate {
			if a.writeFailDue(out) {
				shotNote = "\n[runtime note: 2 consecutive edits failed syntax/build checks. Stop piecemeal guessing — either fix all mismatched symbols in one clean edit after reading the exact error, or call delegate_file (single file) / brother (multi-file) with the exact error.]"
			}
		} else if isCouncilTool(tc.Function.Name) || isBrotherTool(tc.Function.Name) {
			if isCouncilTool(tc.Function.Name) {
				if n := a.councilCount() + 1; n >= 2 {
					shotNote = fmt.Sprintf("\n[runtime note: council review #%d — batch ALL remaining high-impact fixes into ONE final edit round, take ONE verification screenshot, get final sign-off, and finish cleanly.]", n)
				}
			}
			if isBrotherTool(tc.Function.Name) && brotherStopRe.MatchString(out) && !strings.Contains(out, "NOT YET") {
				shotNote += "\n[runtime: " + brotherStopNote + "]"
			} else if (strings.Contains(out, "NOT YET") || strings.Contains(out, "FAIL")) &&
				a.hasTool(toolDelegate) && !a.watch.brotherDown() &&
				a.judgeCount(func(n string) bool { return n == toolDelegate }) < delegateBudget {
				shotNote += "\n[quality nudge: if the 3D geometry is already built and this rejection is CSS/HUD overlap, camera angle/framing, lighting/shadows, tabletop texture, or material roughness/color -> fix ALL of them in ONE batched edit reply (~10s) and re-screenshot (do NOT rewrite a >300-line file whole via delegate_file or it may time out); ONLY call delegate_file if the rejection cites fundamentally broken or missing 3D geometry.]"
			}
		}

		return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: out + shotNote + a.watch.liveNote() + a.brotherAnswer(ctx, false) + timeNote() + a.resultNote, Images: images}, nil
	}

	return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: "tool not found", ToolFailed: true}, nil
}

// isShellFileRead reports whether a bash call is just reading/searching files
// via sed -n / head / cat / grep -n instead of the built-in read_file/grep tools.
func isShellFileRead(input json.RawMessage) bool {
	var args map[string]any
	if json.Unmarshal(input, &args) != nil {
		return false
	}
	cmd := strings.TrimSpace(argString(args, "command"))
	if strings.Contains(cmd, "go test") || strings.Contains(cmd, "npm test") || strings.Contains(cmd, "pytest") {
		return false
	}
	return strings.Contains(cmd, "sed -n ") || shellFileSearch.MatchString(cmd)
}

// shellFileSearch spots grep/find/cat used as a first command on files, where
// the grep, glob and read_file tools are faster (a grep -r walks .git too).
var shellFileSearch = regexp.MustCompile(`(?:^|[;&|]\s*)(?:grep\s+(?:-\w+\s+)*-\w*[rRn]|find\s+\.|cat\s+[\w./-]+\s*$)`)

// consecutiveBashFailCount counts failing bash calls in the current run since
// the last passing bash call or council/brother consultation.
func (a *Agent) consecutiveBashFailCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	n := 0
	for i := len(a.session.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := a.session.Messages[i]
		if m.Role != "tool" {
			continue
		}
		if isCouncilTool(m.ToolName) || isBrotherTool(m.ToolName) {
			break
		}
		if m.ToolName == toolExec {
			if strings.Contains(m.Content, "exit_code: 0") {
				break
			}
			if strings.Contains(m.Content, "exit_code:") {
				n++
			}
		}
	}
	return n
}

// consecutiveBashProbeCount counts bash calls since the last write_file,
// screenshot, or council/brother consultation, catching infinite local
// micro-tuning tunnels even when each probe exits 0.
func (a *Agent) consecutiveBashProbeCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	n := 0
	for i := len(a.session.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := a.session.Messages[i]
		if m.Role != "tool" {
			continue
		}
		if isWriteTool(m.ToolName) || m.ToolName == "screenshot" || isCouncilTool(m.ToolName) || isBrotherTool(m.ToolName) {
			break
		}
		if m.ToolName == toolExec {
			n++
		}
	}
	return n
}

// consecutiveBrokenShotCount counts failing screenshot calls (non-empty problems)
// in the current run since the last clean screenshot or council/brother call.
func (a *Agent) consecutiveBrokenShotCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	n := 0
	for i := len(a.session.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := a.session.Messages[i]
		if m.Role != "tool" {
			continue
		}
		if isCouncilTool(m.ToolName) || isBrotherTool(m.ToolName) {
			break
		}
		if m.ToolName == "screenshot" {
			if strings.Contains(m.Content, `"problems":[]`) {
				break
			}
			if strings.Contains(m.Content, `"problems":`) {
				n++
			}
		}
	}
	return n
}

// Judge budgets. Baseline 2026-12-09 (scripts/eval, 17 runs): brother and
// council took 57% of active time at 100-200s a call, and extra rounds after
// the bar was locked rarely changed the outcome. Visual work keeps the old
// room because pixels can only be judged by them.
func (a *Agent) visualRun() bool {
	if a.session == nil {
		return false
	}
	changed, _ := a.session.visualChange(a.settings.Review.Contract)
	return changed
}

func (a *Agent) councilBudget() int {
	if a.visualRun() {
		return 16
	}
	return 10
}

func (a *Agent) brotherBudget() int {
	if a.visualRun() || a.settings.Review.Contract != "" {
		return 20
	}
	return 10
}

// judgeCount counts answered calls to a judge tool in this run.
func (a *Agent) judgeCount(is func(string) bool) int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	uses := toolUses(a.session)
	n := 0
	for i := runs[len(runs)-1].start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role == "tool" && !m.ToolFailed && is(uses[m.ToolCallID].name) && !councilUnanswered(m) {
			n++
		}
	}
	return n
}

// councilCount counts prior successful council tool calls (visual or code) in this run.
func (a *Agent) councilCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	uses := toolUses(a.session)
	n := 0
	for i := runs[len(runs)-1].start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		if u := uses[m.ToolCallID]; isCouncilTool(u.name) && !councilUnanswered(m) {
			n++
		}
	}
	return n
}

func (a *Agent) runShotCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	n := 0
	for i := runs[len(runs)-1].start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role == "tool" && m.ToolName == "screenshot" {
			n++
		}
	}
	return n
}

// cleanShotCount counts screenshot results with zero reported problems in the current run.
func (a *Agent) cleanShotCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	n := 0
	for i := runs[len(runs)-1].start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role == "tool" && m.ToolName == "screenshot" && !m.ToolFailed && strings.Contains(m.Content, `"problems":[]`) {
			n++
		}
	}
	return n
}

// backoffFor returns how long to wait before the given retry: 5s, doubling
// (5, 10, 20, 40s...), ceilinged by the configured cap. With the default cap
// of a minute and ten retries a turn rides out about seven minutes of
// provider trouble before it gives up.
// retryWaitScale divides the real wait between retries; tests set it high so
// retry paths run in milliseconds. The reported backoff is unchanged.
var retryWaitScale time.Duration = 1

func backoffFor(attempt int, cap time.Duration) time.Duration {
	if cap <= 0 {
		cap = DefaultSettings().Retry.BackoffCap.Std()
	}

	wait := 5 * time.Second
	if wait >= cap {
		return cap
	}
	for range attempt - 1 {
		if wait > cap/2 {
			return cap
		}
		wait *= 2
	}

	return wait
}

// retryAfterHint extracts a server-provided Retry-After wait from an error, if
// present. Returns zero when the error carries no hint, so the caller falls
// back to its own backoff.
func retryAfterHint(err error) time.Duration {
	if err == nil {
		return 0
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.RetryAfter
	}
	return 0
}

// retryable reports whether a failed request is worth another attempt.
//
// HTTP failures are decided by status code against the configured policy, not
// by matching the text of an error message. That distinction matters: an error
// string is a presentation detail, and a retry loop that depends on one breaks
// silently the moment the wording changes.
//
// Transport failures — a dropped connection, a DNS blip, a truncated stream —
// are always retried and are not configurable, because they say nothing about
// whether the request itself was acceptable.
func (a *Agent) retryable(err error) bool {
	if err == nil {
		return false
	}

	// A cancelled turn is caught by chat against its own context before it
	// gets here. A deadline is then the request's own timeout (the HTTP
	// client wraps context.DeadlineExceeded), and a stall is a provider that
	// went silent: both are transient. Treating them as cancellation meant
	// timeouts were never retried.
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrStreamStalled) {
		return true
	}

	var apiErr *APIError
	if errors.As(err, &apiErr) {
		policy := a.settings.Retry
		if len(policy.OnStatus) == 0 {
			policy = DefaultSettings().Retry
		}

		return policy.Retryable(apiErr.Status)
	}

	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		return true
	}

	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}

	// A socket that failed while connecting or reading is a transport failure
	// whatever its errno: Windows reports a dead peer as WSAETIMEDOUT or
	// WSAECONNRESET, which match neither Timeout() nor the POSIX constants.
	var opErr *net.OpError
	if errors.As(err, &opErr) && (opErr.Op == "read" || opErr.Op == "dial") {
		return true
	}

	return false
}

// joinNotes joins the non-empty notes with a blank line.
func joinNotes(notes ...string) string {
	var keep []string
	for _, n := range notes {
		if n != "" {
			keep = append(keep, n)
		}
	}
	return strings.Join(keep, "\n\n")
}
