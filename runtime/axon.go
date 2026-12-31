// Package axon is the vocabulary an embedder builds with: the types you
// construct, implement or inspect when you use the runtime in
// github.com/atakang7/axon/agent.
//
// It exists as its own package for one reason. Everything below the public
// API lives under internal/, which makes it unreachable — and also makes it
// undocumentable: `go doc agent.Tool` on an alias into an internal package
// prints the alias and stops, so a caller could not discover that a Tool has a
// Name, a Schema or an Fn without reading the source. The types you have to
// build belong somewhere you can read about them.
//
// This package is a leaf. It holds no behaviour, imports nothing from this
// module, and every layer above may import it.
//
//	model, err := axon.Model(...)   // implement, or use agent.OpenAI
//	tool := axon.Tool{...}          // construct
//	agent.New(agent.Config{...})    // drive
package axon

import (
	"context"
	"encoding/json"
)

// ---------------------------------------------------------------------------
// The model
// ---------------------------------------------------------------------------

// Model is an LLM the runtime can talk to. It is the whole contract.
//
// Implement it to reach a provider that is not OpenAI-compatible, to route
// through your own gateway, or to supply a deterministic fake so an agent's
// turn loop can be driven in tests with no network and no API key.
// agent.OpenAI returns the implementation that ships.
type Model interface {
	Complete(ctx context.Context, req Request) (*Msg, error)
}

// Request is one completion.
type Request struct {
	// Messages is the conversation as the model should see it.
	Messages []Msg

	// Tools the model may call. Empty means none.
	Tools []ToolSpec

	// MaxTokens caps this one reply. Zero means the model's own default.
	//
	// On providers that bill reasoning against this cap, a reasoning model
	// can spend the whole budget thinking and be cut off before it emits a
	// single content token. A cap sized for the answer alone is how a working
	// model returns nothing.
	MaxTokens int

	// ReasoningEffort overrides the client's configured reasoning.effort for
	// this single request when non-empty (e.g. "low" after a runaway spiral).
	ReasoningEffort string

	// CacheKey is a stable per-session identifier sent as a prompt cache hint
	// when supported by the model plug to keep consecutive turns on the same
	// warm prefix-cache replica.
	CacheKey string

	// ResponseFormat constrains the shape of the reply, forwarded verbatim as
	// the request's "response_format" field. Zero value sends nothing.
	//
	// This is the supported way to get JSON out of a reasoning model: the
	// model still thinks in reasoning tokens, but the answer it finally emits
	// is grammar-constrained to the schema and lands in Content, where a
	// caller can parse it without scraping prose for braces.
	ResponseFormat json.RawMessage

	// InputLimit is this request's estimated input-token ceiling. Zero means
	// HardContextLimit, the main agent's budget. Curator calls raise it: their
	// job is to see the whole context at once.
	InputLimit int

	// Stream receives output as it arrives. The zero value discards it.
	Stream Stream
}

type Stream struct {
	// Route reports the concrete attempted model and routing reason.
	Route func(model, reason string)
	Token func(text string)

	Reasoning func(text string)

	ToolArgs func(name, delta string)

	// Usage reports the token totals from the stream's final chunk, if the
	// provider includes them, plus the USD cost when the provider reports one
	// (zero otherwise). It is called at most once per response, after the last
	// chunk. A provider that omits usage never calls it.
	Usage func(prompt, completion int, cost float64)

	// Cached receives how many of the prompt tokens the provider served from
	// its prompt cache (e.g. prompt_tokens_details.cached_tokens), just before
	// Usage. Optional.
	Cached func(tokens int)
}

// Provider is one endpoint: base URL, model name, credentials, and any
// provider-specific routing options, which are forwarded verbatim as the
// request's "provider" field.
//
// How you decide which provider to use — a config file, flags, an environment
// cascade — is yours to choose. The runtime only wants the resolved answer.
type Provider struct {
	// Name labels the provider, e.g. "primary" or "local".
	Name string

	// BaseURL is the API root. "/v1" is appended when absent. Required.
	BaseURL string

	// Model is the model identifier the provider expects. Required.
	Model string

	// APIKey is sent as a bearer token when set.
	APIKey string

	// Vision says whether the model accepts image input. Nil leaves it to the
	// model plug (or text-only when no plug says otherwise).
	Vision *bool

	// Extra is provider-specific routing JSON, passed through untouched.
	Extra json.RawMessage
}

// ---------------------------------------------------------------------------
// Conversation
// ---------------------------------------------------------------------------

// Msg is one entry in the conversation. A session's message log is
// append-only: nothing here is rewritten after it is recorded.
//
// Parked is set by the pruner. It means the projection sent to the model
// carries a one-line breadcrumb in place of Content; Content itself is never
// modified, so the full history survives for audit.
type Msg struct {
	Role string `json:"role"`

	Content string `json:"content,omitempty"`

	// Images are local image files attached to a user message. The log keeps
	// the paths; each request reads the files and sends them as image parts.
	Images []string `json:"images,omitempty"`

	Reasoning string `json:"reasoning,omitempty"`

	ToolCalls []ToolCall `json:"tool_calls,omitempty"`

	ToolCallID string `json:"tool_call_id,omitempty"`

	ToolName string `json:"tool_name,omitempty"`

	// ToolFailed is historical metadata, stripped from provider projections.
	ToolFailed bool `json:"tool_failed,omitempty"`

	// SentImage notes, on a reviewer's result, that the reviewer was shown an
	// image the runtime may have attached itself. Stripped like ToolFailed.
	SentImage bool `json:"sent_image,omitempty"`

	ID string `json:"id,omitempty"`

	Parked bool `json:"parked,omitempty"`

	ParkSummary string `json:"park_summary,omitempty"`

	ParkReason string `json:"park_reason,omitempty"`
}

// ToolCall is the model's request to invoke one tool. Arguments is raw JSON
// as the model emitted it, which is not guaranteed to match the schema.
type ToolCall struct {
	ID string `json:"id,omitempty"`

	Type string `json:"type,omitempty"`

	Function struct {
		Name string `json:"name"`

		Arguments string `json:"arguments"`
	} `json:"function"`

	origin callOrigin // who asked; never stored, see tool_role.go
}

type Tool struct {
	// Name is what the model calls. Required. It must not collide with any
	// built-in tool enabled in Config.Builtins.
	Name string

	// Description tells the model when to reach for this tool. Optional, but a
	// tool the model cannot tell apart from the others will not get called.
	Description string

	// Schema is the JSON Schema for Fn's arguments. Required; use
	// map[string]any{"type": "object"} for a tool that takes none. It is not
	// optional because providers disagree about what a null parameter schema
	// means, and the disagreement surfaces as a rejected request.
	Schema map[string]any

	// Fn runs the tool. The context is turn-scoped: it is cancelled when the
	// turn is interrupted, so long-running work should honour it.
	Fn func(ctx context.Context, args json.RawMessage) (string, error)

	// When lists the moments (the same names nudges use) at which OnMoment is
	// called. A tool without it only runs when the model asks.
	When     []Moment
	OnMoment func(ctx context.Context, ev MomentEvent) (MomentOutcome, error)

	gate *callGate // what the runtime does around this tool's calls
}

// ToolSpec is a tool as the model sees it: name, description, schema, and
// deliberately no implementation.
//
// This is the contract that keeps the model layer independent of the execution
// layer. The runtime projects each Tool down to a ToolSpec at the call
// boundary, so a Model implementation can never reach a tool's behaviour —
// only its shape.
type ToolSpec struct {
	Name string

	Description string

	Schema map[string]any
}
