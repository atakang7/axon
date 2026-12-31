package axon

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/netx"
)

// ---------------------------------------------------------------------------
// Configuration & Types
// ---------------------------------------------------------------------------

// errorBodyLimit caps how much of a failed response is kept: enough for a
// provider's JSON error, short of an HTML error page from a proxy.
const errorBodyLimit = 4096

// ClientConfig configures the shipped Model implementation.
//
// Every zero value falls back to DefaultSettings, so a client constructed with
// only a Provider behaves exactly as the documented defaults say.
type ClientConfig struct {
	// Provider is the endpoint, model name and credentials. Required.
	Provider Provider

	// MaxTokens is the default cap when a Request does not set its own.
	MaxTokens int

	// ContextLimit is the request's input-token ceiling. Zero means the
	// default, DefaultContextLimit; to send requests of any size, set
	// Unlimited instead. See ModelConfig.Limit.
	ContextLimit int

	// Unlimited turns the input budget off for this client: no request is
	// refused for its estimated size. It is what model.context_limit: 0
	// resolves to.
	Unlimited bool

	// ReasoningEffort is forwarded as reasoning.effort.
	ReasoningEffort string

	// ExcludeReasoning asks the provider to omit reasoning tokens entirely.
	ExcludeReasoning bool

	// WebSearch enables OpenRouter's web search plugin.
	WebSearch bool

	// Verbosity forwards OpenRouter's verbosity control.
	Verbosity string

	// Temperature overrides sampling temperature when non-nil.
	Temperature *float64

	// ProviderSort prioritizes OpenRouter endpoints ("price", "throughput", "latency").
	ProviderSort string

	// ProviderZDR restricts OpenRouter routing to Zero Data Retention endpoints.
	ProviderZDR bool

	// MiddleOut enables OpenRouter's middle-out transform.
	MiddleOut bool

	// RequestTimeout bounds one whole streamed response.
	RequestTimeout time.Duration

	// IdleTimeout bounds the gap between two chunks, so a provider that goes
	// silent mid-response fails fast rather than holding the turn for the
	// whole of RequestTimeout.
	IdleTimeout time.Duration

	// Transport overrides http.DefaultTransport when non-nil (mTLS, proxy,
	// offline fakes).
	Transport http.RoundTripper

	// Offline rejects non-loopback outbound HTTP requests.
	Offline bool
}

// APIError is a non-2xx response from the provider.
//
// It carries the status as a number so callers can branch on it. The retry
// loop has to tell a rate limit from a bad request, and deciding that by
// matching the text of a message makes retry behaviour depend on wording
// nobody thinks of as load-bearing.
type APIError struct {
	// Status is the HTTP status code.
	Status int

	// Body is the response body, truncated to errorBodyLimit. Providers put
	// the actual reason here — an unknown model, an expired key — and
	// discarding it costs hours.
	Body string

	// RetryAfter is the duration the server asked us to wait before retrying,
	// parsed from the Retry-After response header. Zero means the server did
	// not provide one, so the caller should fall back to its own backoff.
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("API error %d", e.Status)
	}

	return fmt.Sprintf("API error %d: %s", e.Status, e.Body)
}

// Client is an OpenAI-compatible streaming Model. Safe for concurrent use.
type Client struct {
	requireCompleteStream bool
	http                  *http.Client
	baseURL               string
	cfg                   ClientConfig
	router                *costRouter // nil: OpenRouter's own routing
}

// ---------------------------------------------------------------------------
// Client Constructors & Methods
// ---------------------------------------------------------------------------

// NewClient builds a Model for any OpenAI-compatible endpoint.
func NewClient(cfg ClientConfig) (*Client, error) {
	url := strings.TrimRight(cfg.Provider.BaseURL, "/")
	if url == "" {
		return nil, fmt.Errorf("provider %q has no base_url", cfg.Provider.Name)
	}

	if !strings.HasSuffix(url, "/v1") {
		url += "/v1"
	}

	defaults := DefaultSettings().Model

	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = defaults.MaxTokens
	}
	if cfg.ContextLimit <= 0 {
		cfg.ContextLimit = DefaultContextLimit
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaults.RequestTimeout.Std()
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = defaults.IdleTimeout.Std()
	}

	return &Client{
		http: netx.NewClient(netx.Options{
			Timeout:       cfg.RequestTimeout,
			Transport:     cfg.Transport,
			Offline:       cfg.Offline,
			AllowLoopback: true,
		}),
		baseURL: url,
		cfg:     cfg,
	}, nil
}

// Model reports which model this client talks to.
func (c *Client) Model() string {
	return c.cfg.Provider.Model
}

// Complete sends one request and assembles the reply, invoking req.Stream as output arrives.
func (c *Client) Complete(ctx context.Context, req Request) (*Msg, error) {
	// Every reply's prompt_tokens calibrates the meter for this model.
	payload, sizeErr := requestPayloadBytes(req)
	if sizeErr == nil {
		report := req.Stream.Usage
		req.Stream.Usage = func(prompt, completion int, cost float64) {
			meter.observe(c.Model(), payload, prompt)
			if report != nil {
				report(prompt, completion, cost)
			}
		}
	}
	if c.router != nil && len(c.cfg.Provider.Extra) == 0 {
		if sizeErr == nil {
			var note string
			req.provider, note = c.router.route(ctx, meter.tokens(c.Model(), payload), len(req.Tools) > 0)
			if note != "" && req.Stream.Route != nil {
				req.Stream.Route(c.Model(), note)
			}
		}
		var cached int
		gotCached, report := req.Stream.Cached, req.Stream.Usage
		req.Stream.Cached = func(n int) {
			cached = n
			if gotCached != nil {
				gotCached(n)
			}
		}
		req.Stream.Usage = func(prompt, completion int, cost float64) {
			c.router.observe(prompt, cached, completion)
			if report != nil {
				report(prompt, completion, cost)
			}
		}
	}
	body, err := c.requestBody(req)
	if err != nil {
		return nil, err
	}

	open := func(ctx context.Context) (io.ReadCloser, error) { return c.open(ctx, body) }
	if d := hedgeDelay(); d > 0 {
		a := hedged(ctx, d, open)
		defer a.cancel()
		if a.err != nil {
			return nil, a.err
		}
		defer a.body.Close()
		return readStream(a.ctx, a.r, req.Stream, a.cancel, c.cfg.IdleTimeout, c.requireCompleteStream)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rc, err := open(ctx)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return readStream(ctx, rc, req.Stream, cancel, c.cfg.IdleTimeout, c.requireCompleteStream)
}

// open sends one request and returns its body once the status is OK.
func (c *Client) open(ctx context.Context, body []byte) (io.ReadCloser, error) {
	httpReq, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		c.baseURL+"/chat/completions",
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, err
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Cache-Control", "no-cache")

	if key := c.cfg.Provider.APIKey; key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	setAttribution(httpReq.Header)

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyLimit))
		if resp.StatusCode == http.StatusTooManyRequests {
			throttled.Store(time.Now().Add(throttleQuiet).UnixNano())
		}
		return nil, &APIError{
			Status:     resp.StatusCode,
			Body:       strings.TrimSpace(string(detail)),
			RetryAfter: max(parseRetryAfter(resp.Header.Get("Retry-After")), parseRateReset(resp.Header.Get("X-RateLimit-Reset"))),
		}
	}

	return resp.Body, nil
}

// wireMessages is the conversation as the provider receives it. Reasoning
// from the current turn (after the last user message) goes back with its
// reply, so the model continues its plan across tool calls instead of
// re-deriving it on every call: without it a 2026-12-19 run thought ~3x as
// much per call and dropped half-made plans. Reasoning from earlier turns is
// dropped; providers ignore it and it would be paid again.
func wireMessages(msgs []Msg) []Msg {
	last := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			last = i
			break
		}
	}
	for i := 0; i < last; i++ {
		if msgs[i].Reasoning == "" {
			continue
		}
		out := append([]Msg(nil), msgs...)
		for j := i; j < last; j++ {
			out[j].Reasoning = ""
		}
		return out
	}
	return msgs
}

// cacheMarked adds prompt-cache breakpoints for models that cache only where
// the request marks it (Anthropic's, directly or through OpenRouter); every
// other model caches a repeated prefix by itself and gets msgs unchanged.
// Without the marks every request paid the whole context at the full price:
// the eval of 2026-10-28 measured a 0% cache hit for Claude against 74-84%
// for MiMo. The breakpoints are the system message, which with the tools
// before it is the stable prefix, and the last two messages with text, so
// each request reads the previous one's prefix from the cache. Anthropic
// allows four.
func cacheMarked(msgs []Msg, model string) any {
	if !needsCacheMarks(model) || len(msgs) == 0 {
		return msgs
	}
	raw, err := json.Marshal(msgs)
	if err != nil {
		return msgs
	}
	var out []map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return msgs
	}
	mark := func(i int) bool {
		text, ok := out[i]["content"].(string)
		if !ok || text == "" {
			return false
		}
		out[i]["content"] = []map[string]any{{"type": "text", "text": text, "cache_control": map[string]string{"type": "ephemeral"}}}
		return true
	}
	if msgs[0].Role == "system" {
		mark(0)
	}
	for i, marked := len(out)-1, 0; i > 0 && marked < 2; i-- {
		if mark(i) {
			marked++
		}
	}
	return out
}

func needsCacheMarks(model string) bool {
	m := strings.ToLower(model)
	return strings.HasPrefix(m, "anthropic/") || strings.HasPrefix(m, "claude") ||
		strings.HasPrefix(m, "google/") || strings.HasPrefix(m, "gemini")
}

// withWireReasoning attaches the wire field providers actually read when
// replaying current-turn reasoning across tool calls:
//   - OpenRouter requires `reasoning_details: [{"type":"reasoning.text","text":...}]`
//     (it ignores both `reasoning` and `reasoning_content` on inbound messages).
//   - Direct OpenAI-compatible providers (e.g. DeepSeek API) read `reasoning_content`.
func withWireReasoning(messages any, isOpenRouter bool) any {
	switch m := messages.(type) {
	case []Msg:
		has := false
		for i := range m {
			if m[i].Role == "assistant" && m[i].Reasoning != "" {
				has = true
				break
			}
		}
		if !has {
			return messages
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return messages
		}
		var out []map[string]any
		if json.Unmarshal(raw, &out) != nil {
			return messages
		}
		applyWireReasoning(out, isOpenRouter)
		return out
	case []map[string]any:
		applyWireReasoning(m, isOpenRouter)
		return m
	default:
		return messages
	}
}

func applyWireReasoning(msgs []map[string]any, isOpenRouter bool) {
	for _, m := range msgs {
		if m["role"] != "assistant" {
			continue
		}
		text, ok := m["reasoning"].(string)
		if !ok || text == "" {
			continue
		}
		if isOpenRouter {
			m["reasoning_details"] = []map[string]any{{"type": "reasoning.text", "text": text}}
		} else {
			m["reasoning_content"] = text
		}
	}
}

func (c *Client) requestBody(req Request) ([]byte, error) {
	tools := make([]map[string]any, len(req.Tools))
	for i, t := range req.Tools {
		tools[i] = map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  t.Schema,
			},
		}
	}

	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = c.cfg.MaxTokens
	}

	isOR := strings.Contains(strings.ToLower(c.cfg.Provider.BaseURL), "openrouter.ai")

	body := map[string]any{
		"model":          c.cfg.Provider.Model,
		"messages":       withWireReasoning(withImageParts(cacheMarked(wireMessages(req.Messages), c.cfg.Provider.Model), c.acceptsImages()), isOR),
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"max_tokens":     maxTokens,
	}

	if len(tools) > 0 {
		body["tools"] = tools
		body["parallel_tool_calls"] = true
	}

	if len(req.ResponseFormat) > 0 {
		body["response_format"] = req.ResponseFormat
	}

	effort := c.cfg.ReasoningEffort
	if req.ReasoningEffort != "" {
		effort = req.ReasoningEffort
	}
	if effort != "" || c.cfg.ExcludeReasoning {
		reasoning := map[string]any{}
		if effort != "" {
			reasoning["effort"] = effort
		}
		if c.cfg.ExcludeReasoning {
			reasoning["exclude"] = true
			body["include_reasoning"] = false
		}
		body["reasoning"] = reasoning
	}

	if len(c.cfg.Provider.Extra) > 0 {
		body["provider"] = c.cfg.Provider.Extra
	} else if len(req.provider) > 0 {
		body["provider"] = req.provider
	}

	if c.cfg.Temperature != nil {
		body["temperature"] = *c.cfg.Temperature
	}
	if isOR {
		if c.cfg.WebSearch {
			body["plugins"] = []map[string]any{{"id": "web"}}
		}
		if c.cfg.Verbosity != "" {
			body["verbosity"] = c.cfg.Verbosity
		}
		if c.cfg.MiddleOut {
			body["transforms"] = []string{"middle-out"}
		}
		if c.cfg.ProviderSort != "" || c.cfg.ProviderZDR {
			prov := map[string]any{}
			switch existing := body["provider"].(type) {
			case map[string]any:
				for k, v := range existing {
					prov[k] = v
				}
			case json.RawMessage:
				_ = json.Unmarshal(existing, &prov)
			}
			if c.cfg.ProviderSort != "" {
				prov["sort"] = c.cfg.ProviderSort
			}
			if c.cfg.ProviderZDR {
				prov["zdr"] = true
			}
			body["provider"] = prov
		}
	}

	if req.CacheKey != "" {
		base := strings.ToLower(c.cfg.Provider.BaseURL)
		if strings.Contains(base, "openrouter.ai") || strings.Contains(base, "openai.com") {
			body["prompt_cache_key"] = req.CacheKey
		}
	}

	return json.Marshal(body)
}

// ---------------------------------------------------------------------------
// Server-Sent Events (SSE) Processing
// ---------------------------------------------------------------------------

// reply accumulates a streamed response. Tool calls arrive as fragments keyed by index.
type reply struct {
	streamErr        error
	complete         bool
	truncated        bool
	content          strings.Builder
	reasoningContent strings.Builder
	toolArgs         map[int]*strings.Builder
	toolMeta         map[int]ToolCall
	usage            usage
}

// usage is the token accounting carried by a stream's final chunk, when the
// provider includes it. Providers disagree on field names, so this is the
// normalized shape; parsing normalizes into it. Cost is the USD charge for
// the call when the provider reports one (OpenRouter fills it), zero otherwise.
type usage struct {
	PromptTokens     int
	CompletionTokens int
	Cost             float64
	CachedTokens     int
}

// reportUsage delivers any usage the stream carried to the caller, once.
// Cached is reported before Usage so a caller can fold both into one record.
func (r *reply) reportUsage(stream Stream) {
	if stream.Cached != nil && r.usage.PromptTokens != 0 {
		stream.Cached(r.usage.CachedTokens)
	}
	if stream.Usage != nil && (r.usage.PromptTokens != 0 || r.usage.CompletionTokens != 0 || r.usage.Cost != 0) {
		stream.Usage(r.usage.PromptTokens, r.usage.CompletionTokens, r.usage.Cost)
	}
}

// ErrStreamStalled is a provider that went silent mid-response; retryable.
var ErrStreamStalled = errors.New("stream stalled")

// readStream consumes the SSE body until the server closes it, applying an
// idle timeout so a silent provider fails fast instead of hanging the turn.
func readStream(ctx context.Context, body io.Reader, stream Stream, cancel context.CancelFunc, idleTimeout time.Duration, requireComplete ...bool) (*Msg, error) {
	out := &reply{
		toolArgs: map[int]*strings.Builder{},
		toolMeta: map[int]ToolCall{},
	}

	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)

	var stalled atomic.Bool
	idle := time.AfterFunc(idleTimeout, func() {
		stalled.Store(true)
		cancel()
	})
	defer idle.Stop()

	// Keepalive comments (": OPENROUTER PROCESSING") count as life only until
	// the first data line: once a reply streams, a provider that sends only
	// keepalives has stalled mid-response (a 121 s stall on 2026-12-12).
	started := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data:") {
			started = true
		}
		if !started || strings.HasPrefix(line, "data:") {
			idle.Reset(idleTimeout)
		}
		out.consume(line, stream)
	}

	if stalled.Load() {
		return nil, fmt.Errorf("%w: no data for %s (provider went silent mid-response)", ErrStreamStalled, idleTimeout)
	}

	if err := sc.Err(); err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	out.reportUsage(stream)
	if out.streamErr != nil {
		return nil, out.streamErr
	}
	if len(requireComplete) > 0 && requireComplete[0] && (!out.complete || out.truncated) {
		return nil, fmt.Errorf("incomplete provider response")
	}
	return out.message(), nil
}

// streamChunk is one SSE event of a chat completion stream.
type streamChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		FinishReason string      `json:"finish_reason"`
		Delta        streamDelta `json:"delta"`
	} `json:"choices"`
	Usage *streamUsage `json:"usage"`
}

type streamDelta struct {
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content"`
	// OpenRouter streams a model's thinking as "reasoning";
	// reasoning_content is the DeepSeek-native name.
	Reasoning string           `json:"reasoning"`
	ToolCalls []streamToolCall `json:"tool_calls"`
}

type streamToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// streamUsage arrives on the stream's final chunk. Providers disagree on the
// field names of cached tokens, so all of them are read.
type streamUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	// OpenRouter sends cost as a plain float, not an object.
	Cost                 float64 `json:"cost"`
	CacheReadInputTokens int     `json:"cache_read_input_tokens"`
	PromptCacheHitTokens int     `json:"prompt_cache_hit_tokens"`
	PromptTokensDetails  struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

// consume applies one SSE line. Anything unparseable is skipped: a malformed
// keep-alive or comment must not abort an otherwise healthy stream.
func (r *reply) consume(text string, stream Stream) {
	data, ok := strings.CutPrefix(text, "data:")
	if ok {
		data = strings.TrimPrefix(data, " ")
	}
	if data == "[DONE]" {
		r.complete = true
		return
	}
	var chunk streamChunk
	if data == "" || json.Unmarshal([]byte(data), &chunk) != nil {
		return
	}
	if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
		r.streamErr = streamError(chunk.Error)
		return
	}
	// The usage chunk often has an empty choices array, so usage is read
	// first: otherwise the caller never sees token totals or cost.
	if chunk.Usage != nil {
		r.addUsage(*chunk.Usage)
	}
	if len(chunk.Choices) == 0 {
		return
	}
	choice := chunk.Choices[0]
	if choice.FinishReason != "" {
		r.complete = true
		if choice.FinishReason == "length" || choice.FinishReason == "content_filter" {
			r.truncated = true
		}
	}
	r.addDelta(choice.Delta, stream)
}

// streamError is an error sent inside a 200 stream. It carries its real status
// in "code" (OpenRouter: 502 provider_unavailable). As an APIError it goes
// through the retry policy like any HTTP failure; as a plain error it ended
// the session on the first provider hiccup (twice in the eval of 2026-10-28).
func streamError(raw json.RawMessage) error {
	detail := string(raw)
	if len(detail) > errorBodyLimit {
		detail = detail[:errorBodyLimit]
	}
	var e struct {
		Code json.Number `json:"code"`
	}
	if json.Unmarshal(raw, &e) == nil {
		if code, err := e.Code.Int64(); err == nil && code >= 400 {
			return &APIError{Status: int(code), Body: "provider stream error: " + detail}
		}
	}
	return fmt.Errorf("provider stream error: %s", detail)
}

func (r *reply) addUsage(u streamUsage) {
	r.usage.PromptTokens = cmp.Or(max(u.PromptTokens, 0), r.usage.PromptTokens)
	r.usage.CompletionTokens = cmp.Or(max(u.CompletionTokens, 0), r.usage.CompletionTokens)
	r.usage.Cost = cmp.Or(max(u.Cost, 0), r.usage.Cost)
	cached := cmp.Or(u.PromptTokensDetails.CachedTokens, u.CacheReadInputTokens, u.PromptCacheHitTokens)
	r.usage.CachedTokens = cmp.Or(max(cached, 0), r.usage.CachedTokens)
}

func (r *reply) addDelta(d streamDelta, stream Stream) {
	if thinking := cmp.Or(d.ReasoningContent, d.Reasoning); thinking != "" {
		r.reasoningContent.WriteString(thinking)
		if stream.Reasoning != nil {
			stream.Reasoning(thinking)
		}
	}
	if d.Content != "" {
		r.content.WriteString(d.Content)
		if stream.Token != nil {
			stream.Token(d.Content)
		}
	}
	for _, tc := range d.ToolCalls {
		r.addToolCall(tc, stream)
	}
}

// addToolCall adds a fragment of a tool call: the first one names it, the
// rest append to its arguments.
func (r *reply) addToolCall(tc streamToolCall, stream Stream) {
	meta, seen := r.toolMeta[tc.Index]
	if !seen {
		r.toolArgs[tc.Index] = &strings.Builder{}
	}
	meta.ID = cmp.Or(meta.ID, tc.ID)
	meta.Type = cmp.Or(meta.Type, tc.Type)
	meta.Function.Name = cmp.Or(meta.Function.Name, tc.Function.Name)
	r.toolMeta[tc.Index] = meta
	r.toolArgs[tc.Index].WriteString(tc.Function.Arguments)
	if stream.ToolArgs != nil && tc.Function.Arguments != "" {
		stream.ToolArgs(meta.Function.Name, tc.Function.Arguments)
	}
}

// message assembles the finished assistant message, ordering tool calls by the
// index the provider gave them so the sequence is stable.
func (r *reply) message() *Msg {
	finalContent := r.content.String()
	finalReasoning := r.reasoningContent.String()

	if len(r.toolMeta) == 0 {
		return &Msg{
			Role:      "assistant",
			Content:   finalContent,
			Reasoning: finalReasoning,
		}
	}

	indices := make([]int, 0, len(r.toolMeta))
	for i := range r.toolMeta {
		indices = append(indices, i)
	}
	sort.Ints(indices)

	calls := make([]ToolCall, 0, len(indices))
	for _, i := range indices {
		tc := r.toolMeta[i]
		tc.Function.Arguments = r.toolArgs[i].String()
		if tc.Function.Arguments == "" {
			// A tool called with no arguments still needs valid JSON, or the
			// provider rejects the follow-up request.
			tc.Function.Arguments = "{}"
		}
		calls = append(calls, tc)
	}

	return &Msg{
		Role:      "assistant",
		Content:   finalContent,
		Reasoning: finalReasoning,
		ToolCalls: calls,
	}
}

// parseRateReset reads X-RateLimit-Reset, the moment (epoch seconds or
// milliseconds) an account-wide limit lifts: a retry before it only fails
// again and adds to the rate that tripped it.
func parseRateReset(v string) time.Duration {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	at := time.Unix(n, 0)
	if n > 1e12 {
		at = time.UnixMilli(n)
	}
	return max(0, time.Until(at))
}

// parseRetryAfter converts a Retry-After header value to a duration. Most
// providers send seconds ("5"), some send an HTTP-date; either way a value
// we cannot parse yields zero so the caller falls back to its own backoff.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}

	if secs, err := strconv.Atoi(v); err == nil {
		if secs > 0 {
			return time.Duration(secs) * time.Second
		}
		return 0
	}

	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t)
		if d > 0 {
			return d
		}
	}

	return 0
}
