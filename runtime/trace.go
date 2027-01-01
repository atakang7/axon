package axon

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// Span is one finished step of a job: a turn of an agent, a model call or a
// tool call. Names and attributes follow the OpenTelemetry conventions for
// generative AI; what those have no name for is under "axon.".
type Span struct {
	TraceID    string            `json:"trace_id"`
	SpanID     string            `json:"span_id"`
	ParentID   string            `json:"parent_span_id,omitempty"`
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	Start      time.Time         `json:"start_time"`
	End        time.Time         `json:"end_time"`
	Resource   map[string]string `json:"resource"`
	Attributes map[string]any    `json:"attributes"`
	Events     []SpanEvent       `json:"events,omitempty"`
	Error      string            `json:"error,omitempty"`
}

// SpanEvent is something that happened during a span.
type SpanEvent struct {
	Time       time.Time      `json:"time"`
	Name       string         `json:"name"`
	Attributes map[string]any `json:"attributes,omitempty"`
}

// TraceStore is where finished spans go. Write is called from the agent's own
// work, from several goroutines at once, so it must be quick and must not fail
// the work: what goes wrong is the store's to report. It doesn't keep the span.
type TraceStore interface {
	Write(Span)
	Close() error
	// String names the place for a person.
	String() string
}

// TraceOpen is what a trace plug gets to open its store.
type TraceOpen struct {
	Settings Settings
	// Tell shows the user one line; it is never nil.
	Tell func(text string)
}

// OpenTraceStore opens a trace plug's store.
type OpenTraceStore func(TraceOpen) (TraceStore, error)

var (
	tracePlugsMu sync.RWMutex
	tracePlugs   = map[string]OpenTraceStore{}
)

// RegisterTraces makes a store available as storage.traces: <use>.
func RegisterTraces(use string, open OpenTraceStore) {
	tracePlugsMu.Lock()
	defer tracePlugsMu.Unlock()
	tracePlugs[use] = open
}

func tracePlug(use string) (OpenTraceStore, bool) {
	tracePlugsMu.RLock()
	defer tracePlugsMu.RUnlock()
	open, ok := tracePlugs[use]
	return open, ok
}

// tracePlugNames lists every accepted storage.traces, for messages.
func tracePlugNames() string {
	tracePlugsMu.RLock()
	defer tracePlugsMu.RUnlock()
	var names []string
	for use := range tracePlugs {
		names = append(names, use)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// OpenTraces opens the traces m asks for; nil when it asks for none.
func (m *Manifest) OpenTraces(settings Settings, tell func(string)) (TraceStore, error) {
	use := m.Storage.Traces.Use
	if use == "" {
		return nil, nil
	}
	open, ok := tracePlug(use)
	if !ok {
		return nil, fmt.Errorf("unknown traces plug %q (expected one of: %s)", use, tracePlugNames())
	}
	if tell == nil {
		tell = func(string) {}
	}
	settings.Traces.Keep = m.Storage.Traces.Keep
	return open(TraceOpen{Settings: settings, Tell: tell})
}

// Whom a model call was for, as axon.role says it.
const (
	roleMain     = "main"
	rolePruner   = "pruner"
	roleExplorer = "explorer"
	roleTitle    = "title"
)

// tracer turns what one agent does into spans. A nil tracer records nothing.
type tracer struct {
	store    TraceStore
	agent    string
	session  *Session
	resource map[string]string
	scrub    *scrubber

	mu   sync.Mutex
	sent map[string][][sha256.Size]byte // by model role and session: the messages of its last request
}

func newTracer(cfg Config, settings Settings, sess *Session) *tracer {
	if cfg.Traces == nil {
		return nil
	}
	host, _ := os.Hostname()
	name := cmp.Or(cfg.Name, "axon")
	res := map[string]string{
		"service.name": name, "service.version": cfg.Version,
		"host.name": host, "process.working_directory": sess.Cwd,
	}
	if cfg.AgentVersion != "" {
		res["agent_version"] = cfg.AgentVersion
	}
	return &tracer{
		store: cfg.Traces, agent: name, session: sess,
		resource: res,
		scrub:    newScrubber(secretValues(settings, cfg.MCPServers)),
		sent:     map[string][][sha256.Size]byte{},
	}
}

// Traces names the place this agent's traces go to; "" when nothing is traced.
func (a *Agent) Traces() string {
	if a.tracer == nil {
		return ""
	}
	return a.tracer.store.String()
}

// liveSpan is a span still going on.
type liveSpan struct {
	t       *tracer
	turn    *liveSpan // the turn it belongs to, which is itself for a turn
	number  int       // of a turn, in its session
	session string    // of a turn

	mu   sync.Mutex
	span Span
}

type (
	liveSpanKey struct{}
	remoteKey   struct{}
)

// remoteParent is a span of another process.
type remoteParent struct{ trace, span string }

func spanOf(ctx context.Context) *liveSpan {
	s, _ := ctx.Value(liveSpanKey{}).(*liveSpan)
	return s
}

// Traceparent is the running span of ctx as the W3C trace-context value, which
// is how another process continues the trace: in the TRACEPARENT of a command,
// the traceparent header of a request, or _meta.traceparent of an ACP message.
// It is "" when nothing is traced.
func Traceparent(ctx context.Context) string {
	if s := spanOf(ctx); s != nil {
		return "00-" + s.span.TraceID + "-" + s.span.SpanID + "-01"
	}
	return ""
}

// WithTraceparent makes what runs under ctx a part of the trace value names. A
// value that isn't one changes nothing.
func WithTraceparent(ctx context.Context, value string) context.Context {
	if p, ok := parseTraceparent(value); ok {
		return context.WithValue(ctx, remoteKey{}, p)
	}
	return ctx
}

func parseTraceparent(value string) (remoteParent, bool) {
	f := strings.Split(strings.TrimSpace(value), "-")
	if len(f) < 4 || len(f[1]) != 32 || len(f[2]) != 16 {
		return remoteParent{}, false
	}
	for _, id := range f[1:3] {
		if _, err := hex.DecodeString(id); err != nil || strings.Trim(id, "0") == "" {
			return remoteParent{}, false
		}
	}
	return remoteParent{f[1], f[2]}, true
}

// continueTrace makes what cmd does a part of the trace; "" leaves cmd alone.
// cmd.Dir must be set by now, since it decides cmd's PWD.
func continueTrace(cmd *exec.Cmd, traceparent string) {
	if traceparent != "" {
		cmd.Env = append(cmd.Environ(), "TRACEPARENT="+traceparent)
	}
}

func newID(bytes int) string {
	b := make([]byte, bytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (t *tracer) start(ctx context.Context, name, kind string, attrs map[string]any) (context.Context, *liveSpan) {
	s := &liveSpan{t: t, span: Span{SpanID: newID(8), Name: name, Kind: kind, Start: time.Now(), Resource: t.resource, Attributes: attrs}}
	if up := spanOf(ctx); up != nil {
		s.span.TraceID, s.span.ParentID, s.turn = up.span.TraceID, up.span.SpanID, up.turn
	} else if p, ok := ctx.Value(remoteKey{}).(remoteParent); ok {
		s.span.TraceID, s.span.ParentID = p.trace, p.span
	} else {
		s.span.TraceID = newID(16)
	}
	if s.turn != nil {
		attrs["axon.turn"], attrs["gen_ai.conversation.id"] = s.turn.number, s.turn.session
	} else {
		attrs["gen_ai.conversation.id"] = t.session.ID
	}
	attrs["gen_ai.agent.name"] = t.agent
	return context.WithValue(ctx, liveSpanKey{}, s), s
}

func (s *liveSpan) set(key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.span.Attributes[key] = value
}

func (s *liveSpan) event(at time.Time, name string, attrs map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.span.Events = append(s.span.Events, SpanEvent{Time: at, Name: name, Attributes: attrs})
}

// end scrubs the span and hands it over.
func (s *liveSpan) end(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.span.Error = s.t.scrub.text(err.Error())
		s.span.Attributes["error.type"] = errorType(err)
	}
	s.span.End = time.Now()
	s.span.Attributes = s.t.scrub.value(s.span.Attributes).(map[string]any)
	for i, e := range s.span.Events {
		if e.Attributes != nil {
			s.span.Events[i].Attributes = s.t.scrub.value(e.Attributes).(map[string]any)
		}
	}
	s.t.store.Write(s.span)
}

// startTurn opens the span of one user message, under what started this agent
// if something did.
func (t *tracer) startTurn(ctx context.Context, input string) (context.Context, *liveSpan) {
	if spanOf(ctx) == nil && ctx.Value(remoteKey{}) == nil {
		// Whoever started this process waits for its first turn; what the user
		// asks here later is a job of its own.
		ctx = WithTraceparent(ctx, os.Getenv("TRACEPARENT"))
	}
	_ = os.Unsetenv("TRACEPARENT")
	ctx, s := t.start(ctx, "invoke_agent "+t.agent, "INTERNAL", map[string]any{
		"gen_ai.operation.name":        "invoke_agent",
		"gen_ai.input.messages":        []any{otelMessage(Msg{Role: "user", Content: input})},
		"axon.turn":                    t.session.Turn + 1,
		"gen_ai.agent.invocation.root": spanOf(ctx) == nil && ctx.Value(remoteKey{}) == nil,
	})
	s.turn, s.number, s.session = s, t.session.Turn+1, t.session.ID
	return ctx, s
}

// note keeps the events that explain a turn on the turn's own span.
func (t *tracer) note(ctx context.Context, e Event) {
	s := spanOf(ctx)
	if s == nil || s.turn == nil {
		return
	}
	attrs := map[string]any{}
	switch e.Kind {
	case KindInfo, KindError, KindPruneStart, KindPruneEnd:
	default:
		return
	}
	if e.Text != "" {
		attrs["text"] = e.Text
	}
	if e.Err != nil {
		attrs["error"] = e.Err.Error()
	}
	if p := e.Prune; p != nil {
		attrs["before"], attrs["after"] = p.Before, p.After
		if len(p.Rejected) > 0 {
			attrs["rejected"] = p.Rejected
		}
	}
	at := e.Time
	if at.IsZero() {
		at = time.Now()
	}
	s.turn.event(at, "axon."+e.Kind.String(), attrs)
}

func errorType(err error) string {
	var api *APIError
	switch {
	case errors.As(err, &api):
		return fmt.Sprint(api.Status)
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "_OTHER"
}

// model makes m leave a span for every call.
func (t *tracer) model(role string, m Model) Model {
	if t == nil || m == nil {
		return m
	}
	traced := tracedModel{inner: m, role: role, t: t}
	if info, ok := m.(ModelInfo); ok {
		return struct {
			tracedModel
			ModelInfo
		}{traced, info}
	}
	return traced
}

type tracedModel struct {
	inner Model
	role  string
	t     *tracer
}

func (m tracedModel) Complete(ctx context.Context, req Request) (*Msg, error) {
	name := modelName(m.inner)
	tail, same := m.t.newMessages(m.role+" "+m.t.conversation(ctx), req.Messages)
	attrs := map[string]any{
		"gen_ai.operation.name": "chat",
		"gen_ai.request.model":  name,
		"gen_ai.request.stream": true,
		"gen_ai.input.messages": tail,
		"axon.input.unchanged":  same,
		"axon.role":             m.role,
	}
	if p, ok := m.inner.(interface{ ProviderName() string }); ok {
		attrs["gen_ai.provider.name"] = p.ProviderName()
	}
	if req.MaxTokens > 0 {
		attrs["gen_ai.request.max_tokens"] = req.MaxTokens
	}
	if req.ReasoningEffort != "" {
		attrs["gen_ai.request.reasoning.level"] = req.ReasoningEffort
	}
	if len(req.ResponseFormat) > 0 {
		attrs["gen_ai.output.type"] = "json"
	}
	if len(req.Tools) > 0 {
		tools := make([]any, len(req.Tools))
		for i, spec := range req.Tools {
			tools[i] = map[string]any{"type": "function", "name": spec.Name}
		}
		attrs["gen_ai.tool.definitions"] = tools
	}

	ctx, s := m.t.start(ctx, strings.TrimSpace("chat "+name), "CLIENT", attrs)
	clock := newStreamClock(s.span.Start)
	req.Stream = clock.listen(req.Stream, s)
	msg, err := m.inner.Complete(ctx, req)
	clock.report(s)
	if msg != nil {
		s.set("gen_ai.output.messages", []any{otelMessage(*msg)})
	}
	s.end(err)
	return msg, err
}

// conversation is the session ctx works in.
func (t *tracer) conversation(ctx context.Context) string {
	if s := spanOf(ctx); s != nil && s.turn != nil {
		return s.turn.session
	}
	return t.session.ID
}

// newMessages is what a request says that the role's last one did not, and how
// many messages it repeats: a conversation is stored once, not once per call.
func (t *tracer) newMessages(whose string, msgs []Msg) (tail []any, same int) {
	sums := make([][sha256.Size]byte, len(msgs))
	for i, msg := range msgs {
		b, _ := json.Marshal(msg)
		sums[i] = sha256.Sum256(b)
	}
	t.mu.Lock()
	last := t.sent[whose]
	t.sent[whose] = sums
	t.mu.Unlock()
	for same < len(sums) && same < len(last) && sums[same] == last[same] {
		same++
	}
	tail = make([]any, 0, len(msgs)-same)
	for _, msg := range msgs[same:] {
		tail = append(tail, otelMessage(msg))
	}
	return tail, same
}

// otelMessage is msg in the form the conventions give a message.
func otelMessage(msg Msg) map[string]any {
	parts := []any{}
	if msg.Reasoning != "" {
		parts = append(parts, map[string]any{"type": "reasoning", "content": msg.Reasoning})
	}
	switch {
	case msg.Role == "tool":
		parts = append(parts, map[string]any{"type": "tool_call_response", "id": msg.ToolCallID, "response": msg.Content})
	case msg.Content != "":
		parts = append(parts, map[string]any{"type": "text", "content": msg.Content})
	}
	for _, image := range msg.Images {
		part := map[string]any{"type": "uri", "modality": "image", "uri": image}
		if strings.HasPrefix(image, "data:") {
			part["uri"] = "data:" // the picture itself is not kept twice
		}
		parts = append(parts, part)
	}
	for _, tc := range msg.ToolCalls {
		parts = append(parts, map[string]any{"type": "tool_call", "id": tc.ID, "name": tc.Function.Name, "arguments": tc.Function.Arguments})
	}
	return map[string]any{"role": msg.Role, "parts": parts}
}

// streamClock splits the time of a model call into waiting, thinking, writing
// text and writing tool arguments. A pause belongs to what came before it.
type streamClock struct {
	mu          sync.Mutex
	last, first time.Time
	doing       string
	took        map[string]time.Duration
}

func newStreamClock(start time.Time) *streamClock {
	return &streamClock{last: start, doing: "wait", took: map[string]time.Duration{}}
}

func (c *streamClock) now(doing string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.took[c.doing] += now.Sub(c.last)
	c.last, c.doing = now, doing
	if c.first.IsZero() {
		c.first = now
	}
}

// listen takes the time of everything that arrives, and passes it on.
func (c *streamClock) listen(to Stream, s *liveSpan) Stream {
	return Stream{
		Route: func(model, reason string) {
			s.event(time.Now(), "axon.route", map[string]any{"gen_ai.request.model": model, "reason": reason})
			if to.Route != nil {
				to.Route(model, reason)
			}
		},
		Token: func(text string) {
			c.now("text")
			if to.Token != nil {
				to.Token(text)
			}
		},
		Reasoning: func(text string) {
			c.now("think")
			if to.Reasoning != nil {
				to.Reasoning(text)
			}
		},
		ToolArgs: func(name, delta string) {
			c.now("args")
			if to.ToolArgs != nil {
				to.ToolArgs(name, delta)
			}
		},
		Cached: func(n int) {
			s.set("gen_ai.usage.cache_read.input_tokens", n)
			if to.Cached != nil {
				to.Cached(n)
			}
		},
		Usage: func(prompt, completion int, cost float64) {
			s.set("gen_ai.usage.input_tokens", prompt)
			s.set("gen_ai.usage.output_tokens", completion)
			s.set("axon.cost", cost)
			if to.Usage != nil {
				to.Usage(prompt, completion, cost)
			}
		},
	}
}

func (c *streamClock) report(s *liveSpan) {
	first := c.first
	c.now(c.doing)
	if !first.IsZero() {
		s.set("gen_ai.response.time_to_first_chunk", first.Sub(s.span.Start).Seconds())
	}
	for _, doing := range []string{"wait", "think", "text", "args"} {
		if d := c.took[doing]; d > 0 {
			s.set("axon."+doing+"_ms", d.Milliseconds())
		}
	}
}

// execTool runs one call and leaves its span.
func (a *Agent) execTool(ctx context.Context, tc ToolCall) (Msg, error) {
	if a.tracer == nil {
		return a.execUntraced(ctx, tc)
	}
	ctx, s := a.tracer.start(ctx, "execute_tool "+tc.Function.Name, "INTERNAL", map[string]any{
		"gen_ai.operation.name":      "execute_tool",
		"gen_ai.tool.name":           tc.Function.Name,
		"gen_ai.tool.call.id":        tc.ID,
		"gen_ai.tool.type":           "function",
		"gen_ai.tool.call.arguments": tc.Function.Arguments,
	})
	msg, err := a.execUntraced(ctx, tc)
	s.set("gen_ai.tool.call.result", msg.Content)
	failed := err
	if failed == nil && msg.ToolFailed {
		line, _, _ := strings.Cut(msg.Content, "\n")
		failed = errors.New(line)
	}
	s.end(failed)
	return msg, err
}
