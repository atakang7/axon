package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Brother's first answer of a run (the bar: criteria, traps, done-check)
// takes minutes. The run does not wait for it: the call returns at once, the
// model reads code and writes the failing test meanwhile, and the answer is
// added to the first tool result after it arrives. A run cannot finish before
// the answer is in and checked against.

const brotherPendingMsg = "brother is setting the bar in the background (~30-60s). Do ONLY independent pre-brother prep (reads, env/benchmark check, non-visual scaffolding) — do NOT start post-brother work (like delegate_file) or run bash sleep loops. Once pre-brother prep is done, simply stop calling tools (1 short line) and the harness will wait cleanly and wake you the instant brother answers."

type pendingBrother struct {
	mu               sync.Mutex
	done             chan struct{}
	out              string
	failed           bool
	delivered        bool
	delegateDeferred bool
	// finish, when set, marks a background delegate_file: it saves brother's
	// files once the answer is in and returns the tool result text.
	finish func(ctx context.Context, out string, failed bool) string
}

// startDelegate runs delegate_file's brother call in the background so the
// model writes the independent files (page, styles, wiring) while brother
// writes the hard one. finish runs when the answer is delivered.
func (a crew) startDelegate(ask func() (string, error), finish func(ctx context.Context, out string, failed bool) string) {
	p := &pendingBrother{done: make(chan struct{}), finish: finish}
	a.brotherMu.Lock()
	a.brother = p
	a.brotherMu.Unlock()
	go func() {
		out, err := ask()
		if err != nil {
			out = err.Error()
		}
		p.mu.Lock()
		p.out, p.failed = out, err != nil
		p.mu.Unlock()
		close(p.done)
	}()
}

// delegatePending reports whether the in-flight background call is a
// delegate_file whose result has not been delivered yet.
func (a crew) delegatePending() bool {
	a.brotherMu.Lock()
	p := a.brother
	a.brotherMu.Unlock()
	if p == nil || p.finish == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.delivered
}

// startBrother runs a brother call in the background and returns the
// placeholder result.
func (a crew) startBrother(ctx context.Context, t Tool, tc ToolCall, input json.RawMessage) string {
	p := &pendingBrother{done: make(chan struct{})}
	a.brotherMu.Lock()
	a.brother = p
	a.brotherMu.Unlock()
	go func() {
		began := time.Now()
		out, err := t.Fn(a.toolContext(context.WithoutCancel(ctx), tc), input)
		a.watch.observe(tc.Function.Name, input, out, err != nil, time.Since(began))
		if err != nil {
			out = err.Error()
		}
		p.mu.Lock()
		p.out, p.failed = out, err != nil
		p.mu.Unlock()
		close(p.done)
	}()
	return brotherPendingMsg
}

// newChatCall reports whether a brother call asked for a fresh chat of its own.
func newChatCall(input json.RawMessage) bool {
	var a struct {
		NewChat bool `json:"new_chat"`
	}
	return json.Unmarshal(input, &a) == nil && a.NewChat
}

// asyncBrother: only a pre-write first brother call (the upfront bar/spec)
// runs in the background; once files have been written, a brother call is
// debugging/review whose answer the model needs synchronously now.
func (a crew) asyncBrother(name string, from callOrigin) bool {
	if !isBrotherTool(name) || from == fromMemory || from == fromIdealCheck {
		return false
	}
	if a.session != nil && a.session.verification().wrote {
		return false
	}
	a.brotherMu.Lock()
	started := a.brother != nil
	a.brotherMu.Unlock()
	return !started && a.judgeCount(isBrotherTool) == 0
}

// waitBrotherPending waits for any in-flight background brother call to finish
// before another call (e.g. delegate_file or a second brother call) uses the
// same brother tab, preventing concurrent prompt collisions.
// brotherInFlight reports whether a background brother call is still running.
// If markDeferred is true and brother is in flight, it records that a
// delegate_file call was deferred so brotherAnswer reminds the model once
// brother's guidance arrives.
func (a crew) brotherInFlight(markDeferred bool) bool {
	a.brotherMu.Lock()
	p := a.brother
	a.brotherMu.Unlock()
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		if markDeferred {
			p.mu.Lock()
			p.delegateDeferred = true
			p.mu.Unlock()
		}
		return true
	}
}

func (a crew) waitBrotherPending(ctx context.Context) {
	a.brotherMu.Lock()
	p := a.brother
	a.brotherMu.Unlock()
	if p == nil {
		return
	}
	select {
	case <-p.done:
	case <-ctx.Done():
	}
}

// brotherAnswer returns the answer once, as soon as it is in; wait blocks
// until it is (or ctx ends). Empty when there is nothing new.
func (a crew) brotherAnswer(ctx context.Context, wait bool) string {
	a.brotherMu.Lock()
	p := a.brother
	a.brotherMu.Unlock()
	if p == nil {
		return ""
	}
	if wait {
		select {
		case <-p.done:
		case <-ctx.Done():
			return ""
		}
	} else {
		select {
		case <-p.done:
		default:
			return ""
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.delivered {
		return ""
	}
	if p.finish != nil {
		return "" // a background delegate_file lands from the loop (delegateResult)
	}
	p.delivered = true
	if p.failed || a.watch.brotherDown() {
		return "\n\n[brother failed and is down for this run: write the acceptance criteria yourself from the request and memory, test each one, and finish.]"
	}
	extra := ""
	if p.delegateDeferred {
		extra = "\n\n[delegate_file is now unblocked — call delegate_file now for the single hardest core file (plus at most 1 small tightly-coupled file via extra_paths, <=400 lines total) so brother writes it cleanly in ~60-110s without timing out.]"
	}
	return "\n\n[brother answered your first call (it arrived after your last tool call):]\n" + p.out + extra
}

func (a crew) resetBrother() {
	a.brotherMu.Lock()
	a.brother = nil
	a.brotherMu.Unlock()
}

// delegateResult lands a finished background delegate_file: it saves
// brother's files and returns the result text, once. wait blocks until
// brother answers. It runs on the loop goroutine, between replies, so the
// writes never race the model's own tool calls.
func (a crew) delegateResult(ctx context.Context, wait bool) string {
	a.brotherMu.Lock()
	p := a.brother
	a.brotherMu.Unlock()
	if p == nil || p.finish == nil {
		return ""
	}
	if wait {
		select {
		case <-p.done:
		case <-ctx.Done():
			return ""
		}
	} else {
		select {
		case <-p.done:
		default:
			return ""
		}
	}
	p.mu.Lock()
	if p.delivered {
		p.mu.Unlock()
		return ""
	}
	p.delivered = true
	out, failed := p.out, p.failed
	p.mu.Unlock()
	return delegateLandedNote + "\n" + p.finish(ctx, out, failed)
}

// runSpend is the spend at the start of the user's request, so brother sees
// what this job alone has cost.
type runSpend struct {
	at       time.Time
	tokens   int
	cost     float64
	requests int
}

func (a crew) markRunStart() {
	a.usageMu.Lock()
	defer a.usageMu.Unlock()
	a.run = runSpend{at: time.Now(), tokens: a.session.PromptTokens + a.session.CompletionTokens, cost: a.session.Cost, requests: a.session.Requests}
}

// runLedger is what this job has spent so far. Brother owns the quality
// direction, and it can only steer what it can see: time, tokens, money,
// iterations, and what was built and checked.
func (a crew) runLedger() string {
	if a.session == nil || a.run.at.IsZero() {
		return ""
	}
	a.usageMu.Lock()
	tokens := a.session.PromptTokens + a.session.CompletionTokens - a.run.tokens
	cost := a.session.Cost - a.run.cost
	iters := a.session.Requests - a.run.requests
	a.usageMu.Unlock()
	writes := a.judgeCount(isWriteTool)
	delegates := a.judgeCount(func(n string) bool { return n == toolDelegate })
	councils := a.judgeCount(isCouncilTool)
	brothers := a.judgeCount(isBrotherTool)
	return fmt.Sprintf("[run ledger] %s elapsed, %d model steps, %dk tokens, $%.2f; %d file writes, %d delegate_file, %d council and %d brother answers (budget %d). You own the quality direction for this job; the executor is a small model that follows you. Name exactly what to build or fix next and what to delegate to you. When quality per minute has flattened against the ideal, say STOP and what to ship.\n\n",
		time.Since(a.run.at).Round(time.Second), iters, tokens/1000, cost, writes, delegates, councils, brothers, a.brotherBudget())
}

// brotherStopRe is brother's final call: a YES that also says STOP ("YES.
// STOP — ship it"). A NOT YET that ends "then STOP and ship" is still a fix.
var brotherStopRe = regexp.MustCompile(`(?is)\bYES\b[^a-z]{0,6}STOP\b`)

const brotherStopNote = "brother, who owns the quality direction, said YES and STOP: the job is done. Make no more edits, screenshots or reviews (a later council FAIL does not reopen it). Write your final report now."

func (a crew) settleBrother(ctx context.Context, t Tool, tc ToolCall, input json.RawMessage) (Msg, bool) {
	learning := tc.origin == fromMemory
	if !learning && a.watch.brotherDown() {
		return toolFailure(tc, "brother is down this run (it failed after its own retries)."), true
	}
	// new_chat: one independent job in a chat of its own (a workflow's item,
	// batch or session). It is neither the run's bar nor a follow-up, so it
	// is not backgrounded, never answered with another call's reply, and
	// not counted against the coding budget.
	freshChat := newChatCall(input)
	if !freshChat && !learning && a.judgeCount(isBrotherTool) >= a.brotherBudget() {
		return toolFailure(tc, fmt.Sprintf("brother budget reached (%d answers this run). You already have the user's bar: apply it yourself, let the tests be the done-check, and finish.", a.brotherBudget())), true
	}
	if a.delegatePending() {
		return toolFailure(tc, "not sent: brother is busy writing your delegate_file in the background (one brother tab). Write the independent files now; ask brother after the delegate result lands."+a.resultNote), true
	}
	if freshChat {
		return Msg{}, false
	}
	if a.asyncBrother(t.Name, tc.origin) {
		return toolReply(tc, a.startBrother(ctx, t, tc, input)+a.resultNote), true
	}
	if !learning && tc.origin != fromIdealCheck {
		if ans := a.brotherAnswer(ctx, true); ans != "" {
			return toolReply(tc, strings.TrimSpace(ans)+a.resultNote), true
		}
	}
	return Msg{}, false
}
