package axon

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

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
