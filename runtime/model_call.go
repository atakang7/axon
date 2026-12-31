package axon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"syscall"
	"time"
)

func (a *Agent) chat(ctx context.Context, tools []Tool) (*Msg, error) {
	if err := a.ensureContextBudget(ctx, tools); err != nil {
		return nil, err
	}
	a.turnStep++
	note := joinNotes(a.crew().idealNote(), a.turnNote)
	a.emit(ctx, Event{Kind: KindAPICall})
	return a.complete(ctx, a.model, Request{
		Messages:        withTurnNote(withNudge(a.session.ContextMessages(a.settings.Pruner.ContextWindow()), a.nudge), note),
		Tools:           toolSpecs(tools),
		CacheKey:        a.session.ID,
		ReasoningEffort: a.adaptiveEffort,
		Stream: Stream{
			Route: func(model, reason string) {
				// Said once while it holds, not before every request.
				if route := model + " (" + reason + ")"; route != a.lastRoute {
					a.lastRoute = route
					a.emit(ctx, Event{Kind: KindInfo, Text: "model route: " + route})
				}
			},
			Token: func(t string) {
				a.emit(ctx, Event{Kind: KindToken, Text: t})
			},
			Reasoning: func(t string) {
				a.emit(ctx, Event{Kind: KindReasoning, Text: t})
			},
			ToolArgs: func(name, delta string) {
				a.emit(ctx, Event{Kind: KindToolArgDelta, Tool: &ToolEvent{Name: name, ArgsDelta: delta}})
			},
		},
	}, a.recordUsage(ctx), false)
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
			a.usageActivity()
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
	if policy.MaxAttempts < 1 {
		policy = DefaultSettings().Retry
	}
	if req.MaxTokens == 0 {
		switch cmp.Or(req.ReasoningEffort, a.settings.Model.ReasoningEffort) {
		case "xhigh", "max":
			req.MaxTokens = max(a.settings.Model.MaxTokens, maxRetryTokens)
		}
	}

	c := modelCall{a: a, req: req, messages: req.Messages, policy: policy, quiet: quiet}
	for attempt := range policy.MaxAttempts {
		if attempt > 0 && !c.retryNow {
			if err := c.backOff(ctx, attempt); err != nil {
				return nil, err
			}
		}
		c.retryNow = false

		msg, loop, err := c.try(ctx, m)
		if loop != "" && ctx.Err() == nil {
			c.retryConcisely(ctx, loop)
			continue
		}
		if err == nil {
			reason := unusableReply(msg)
			if reason == "" {
				return msg, nil
			}
			if !c.retryUnusable(ctx, msg, reason) {
				return nil, c.lastErr
			}
			continue
		}
		if ctx.Err() != nil {
			return nil, err
		}
		c.emit(ctx, Event{Kind: KindError, Err: err})
		c.lastErr = err
		if !a.retryable(err) {
			return nil, err
		}
	}
	return nil, c.lastErr
}

// modelCall is one model answer being fetched, over as many attempts as the
// retry policy allows.
type modelCall struct {
	a        *Agent
	req      Request
	messages []Msg // the request's own messages, before any retry note
	policy   RetryConfig
	quiet    bool

	lastErr      error
	retryNow     bool // the next attempt differs from the last, so waiting gains nothing
	unusable     int
	guardRetries int
}

func (c *modelCall) emit(ctx context.Context, e Event) {
	if !c.quiet {
		c.a.emit(ctx, e)
	}
}

// backOff waits before a repeated attempt.
func (c *modelCall) backOff(ctx context.Context, attempt int) error {
	limit := c.policy.BackoffCap.Std()
	backoff := backoffFor(attempt, limit)
	// A 429 with a Retry-After hint carries the server's own estimate of how
	// long the congestion will last. When that hint exceeds our computed
	// backoff, trust it: it knows its queue better than we do. A shorter hint
	// is a minimum, which our own wait already meets.
	if server := retryAfterHint(c.lastErr); server > backoff {
		backoff = server
		if limit > 0 {
			backoff = min(backoff, limit)
		}
	}
	c.emit(ctx, Event{Kind: KindInfo, Text: fmt.Sprintf("retry %d/%d in %s", attempt+1, c.policy.MaxAttempts, backoff)})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(backoff / retryWaitScale):
		return nil
	}
}

// try makes one attempt. loop is why the reasoning guard cut it short, or "".
// The guard cancels at most twice per answer while the effort steps down, then
// disarms, so it never halts the agent.
func (c *modelCall) try(ctx context.Context, m Model) (msg *Msg, loop string, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if c.guardRetries >= 2 {
		msg, err = m.Complete(ctx, c.req)
		return msg, "", err
	}
	guard := newReasoningGuard(func(string) { cancel() })
	req := c.req
	req.Stream = guard.watch(req.Stream)
	msg, err = m.Complete(ctx, req)
	return msg, guard.Reason(), err
}

// retryConcisely sets up the attempt after a reasoning loop.
func (c *modelCall) retryConcisely(ctx context.Context, reason string) {
	c.guardRetries++
	c.a.guardTrips++
	c.emit(ctx, Event{Kind: KindInfo, Text: "reasoning guard: " + reason + " — retrying concisely"})
	c.req.Messages = withTurnNote(c.messages, reasoningGuardNote)
	c.req.ReasoningEffort = "medium"
	if c.guardRetries > 1 {
		c.req.ReasoningEffort = "low"
	}
	c.retryNow = true
}

// retryUnusable sets up the attempt after a reply that is no answer. It is
// false once such replies used up their retries.
func (c *modelCall) retryUnusable(ctx context.Context, msg *Msg, reason string) bool {
	c.unusable++
	limit := 1
	// A reply that is only thinking ran out of output budget before it
	// answered: the same request fails the same way. The retry gets twice the
	// budget and a note to act. Seen 2026-10-28 with MiMo: two identical
	// retries, 860 s, and a 15-minute task lost.
	if msg != nil && strings.TrimSpace(msg.Reasoning) != "" {
		reason = "the model spent its whole reply thinking and gave no answer or tool call"
		c.req.Messages = withTurnNote(c.messages, onlyThoughtNote)
		c.req.MaxTokens = min(2*max(c.req.MaxTokens, c.a.settings.Model.MaxTokens, DefaultSettings().Model.MaxTokens), maxRetryTokens)
		switch c.req.ReasoningEffort {
		case "", "medium", "high", "xhigh", "max":
			c.req.ReasoningEffort = "low"
		case "low":
			c.req.ReasoningEffort = "minimal"
		}
		limit = maxThinkingRetries
		c.retryNow = true
	}
	c.lastErr = errors.New(reason)
	c.emit(ctx, Event{Kind: KindError, Err: c.lastErr})
	return c.unusable <= limit
}

// maxThinkingRetries bounds retries of replies that were only thinking. An
// empty reply without thinking is retried once; one that thought until its
// budget ran out is retried with a larger budget, a few times at most.
const maxThinkingRetries = 3

// maxRetryTokens caps the output budget a retry after a thinking-only reply
// may grow to, and serves as the floor for high/xhigh/max reasoning effort.
const maxRetryTokens = 65536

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
