// Package view is what an Axon agent shows of itself beyond plain ACP, and the
// orders it takes: the "_axon/…" messages. Any other agent leaves them out, and
// an app goes on without them.
package view

import (
	"encoding/json"
	"errors"
	"time"
)

// The messages an agent sends by itself.
const (
	MethodEvent = "_axon/event"
	MethodState = "_axon/state"
)

// ErrInterrupted is a turn the user stopped.
var ErrInterrupted = errors.New("interrupted")

// Kind says what an Event is about. An unknown one is skipped.
type Kind string

const (
	KindSessionStart Kind = "session_start"
	KindUserInput    Kind = "user_input"
	KindTurnStart    Kind = "turn_start"
	KindAPICall      Kind = "api_call"
	KindToken        Kind = "token"
	KindReasoning    Kind = "reasoning"
	KindAssistantEnd Kind = "assistant_end"
	KindToolArgDelta Kind = "tool_arg_delta"
	KindToolCall     Kind = "tool_call"
	KindToolResult   Kind = "tool_result"
	KindToolError    Kind = "tool_error"
	KindUsage        Kind = "usage"
	KindTurnEnd      Kind = "turn_end"
	KindPruneStart   Kind = "prune_start"
	KindPruneEnd     Kind = "prune_end"
	KindInfo         Kind = "info"
	KindError        Kind = "error"
	KindSessionEnd   Kind = "session_end"
	KindToolProgress Kind = "tool_progress"
)

// Event is one thing the agent did. Only what belongs to its Kind is filled in.
type Event struct {
	Kind    Kind         `json:"kind"`
	Turn    int          `json:"turn"`
	Time    time.Time    `json:"time"`
	Text    string       `json:"text"`
	Tool    *ToolEvent   `json:"tool"`
	Prune   *PruneInfo   `json:"prune"`
	Usage   *UsageInfo   `json:"usage"`
	Session *SessionInfo `json:"session"`
	Err     error        `json:"-"` // "error" on the wire
}

func (e *Event) UnmarshalJSON(b []byte) error {
	type plain Event
	in := struct {
		*plain
		Error string `json:"error"`
	}{plain: (*plain)(e)}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	if in.Error != "" {
		e.Err = errors.New(in.Error)
	}
	return nil
}

// ToolEvent is a tool call. Args and Result come with ACP's own updates.
type ToolEvent struct {
	ID        string
	Name      string
	Args      json.RawMessage
	ArgsDelta string
	Result    string
	BlockID   string
}

// PruneInfo is how large the context was around a checkpoint. Rejected are the
// blocks the curator named that could not be put aside.
type PruneInfo struct {
	Before   int
	After    int
	Rejected []string
}

// UsageInfo is what one model call took. Cost is in dollars, 0 when unknown.
type UsageInfo struct {
	PromptTokens     int
	CompletionTokens int
	Cost             float64
	CachedTokens     int
}

// SessionInfo is the session an agent started or ended.
type SessionInfo struct {
	ID       string
	Cwd      string
	Provider string
	Model    string
	Path     string
	PrunerOn bool
}

// State is everything an idle agent shows of itself.
type State struct {
	Name             string              `json:"name"`
	Provider         string              `json:"provider"`
	Model            string              `json:"model"`
	PrunerModel      string              `json:"pruner_model"`   // "" when the main model decides
	ExplorerModel    string              `json:"explorer_model"` // "" when there is no explorer
	PruneMode        PruneMode           `json:"prune_mode"`
	ContextLimit     int                 `json:"context_limit"` // 0 for no limit
	Providers        map[string][]string `json:"providers"`     // and the models set up for each
	Route            string              `json:"route"`
	OpenRouter       bool                `json:"openrouter"`
	ReasoningEffort  string              `json:"reasoning_effort"`
	Temperature      *float64            `json:"temperature"`
	ModelControls    []ModelControl      `json:"model_controls"`
	ModelOptions     map[string]any      `json:"model_options"`
	Browser          bool                `json:"browser"`
	BrowserAvailable bool                `json:"browser_available"`
	Mentor           bool                `json:"mentor"`
	MentorSite       string              `json:"mentor_site"`
	Maximizer        bool                `json:"maximizer"`
	MentorAvailable  bool                `json:"mentor_available"`
	Favorites        []string            `json:"favorites"`
	Theme            string              `json:"theme"` // from before Terminal kept its own
	Session          Session             `json:"session"`
	Usage            Usage               `json:"usage"`
	Goal             *GoalView           `json:"goal"`
	Todos            []Todo              `json:"todos"`
	Background       bool                `json:"background"` // commands run that end with the agent
}

// Session is the conversation an agent is in.
type Session struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Cwd      string `json:"cwd"`
	Title    string `json:"title"`
	Turn     int    `json:"turn"`
	Messages int    `json:"messages"`
	Edits    []Edit `json:"edits"`
}

// Edit is a file the agent changed.
type Edit struct{ Path string }

// Usage is what the session took so far.
type Usage struct {
	Prompt     int     `json:"prompt"`
	Completion int     `json:"completion"`
	Cached     int     `json:"cached"`
	Requests   int     `json:"requests"`
	Cost       float64 `json:"cost"`
}

// SessionMeta is a saved session in a list.
type SessionMeta struct {
	ID        string
	Path      string
	Cwd       string
	Title     string
	Turn      int
	StartedAt time.Time
	UpdatedAt time.Time
	Current   bool
}

// Todo is one step of the agent's plan: pending, in_progress or completed.
type Todo struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

// GoalView is what the agent works for, and how it will know it is done.
type GoalView struct {
	Goal      string          `json:"goal"`
	Intent    string          `json:"intent"`
	Criteria  []CriterionView `json:"criteria"`
	Unchecked bool            `json:"unchecked,omitempty"` // files changed and nothing says how to check
}

// CriterionView is one criterion and how it stands.
type CriterionView struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	State    string `json:"state"`
	Evidence string `json:"evidence,omitempty"`
	Oracle   string `json:"oracle,omitempty"`
	Note     string `json:"note,omitempty"`
}

// PruneMode is how early the agent trims its context.
type PruneMode string

const (
	PruneLow      PruneMode = "low"
	PruneModerate PruneMode = "moderate"
	PruneExtreme  PruneMode = "extreme"
)

// ContextSnapshot is the agent's next request, block by block.
type ContextSnapshot struct {
	Blocks      []ContextBlock     `json:"blocks"`
	Outside     []ContextBlock     `json:"outside"` // left out, and listed in the request
	Tokens      int                `json:"tokens"`
	Tools       int                `json:"tools"`   // the part of Tokens the tools take
	Trigger     int                `json:"trigger"` // the size that forces a checkpoint
	Limit       int                `json:"limit"`
	Unlimited   bool               `json:"unlimited,omitempty"`
	Checkpoints []CheckpointRecord `json:"checkpoints"`
}

// ContextBlock is one message of the request. State is full, trimmed, folded,
// history, system or state, and for a block left out dropped or stale.
type ContextBlock struct {
	ID     string `json:"id,omitempty"`
	Role   string `json:"role"`
	Tool   string `json:"tool,omitempty"`
	State  string `json:"state"`
	Note   string `json:"note,omitempty"`
	Reason string `json:"reason,omitempty"`
	Tokens int    `json:"tokens"`
	Text   string `json:"text"` // as sent, or as it was before it was left out
}

// CheckpointRecord is one time the agent trimmed its context.
type CheckpointRecord struct {
	At      string   `json:"at"`
	Forced  bool     `json:"forced,omitempty"`
	Before  int      `json:"before"`
	After   int      `json:"after"`
	Kept    []string `json:"kept,omitempty"`
	Trimmed []string `json:"trimmed,omitempty"`
	Dropped []string `json:"dropped,omitempty"`
}

// ControlKind is how an app draws a ModelControl.
type ControlKind string

const (
	ControlBool   ControlKind = "bool"
	ControlChoice ControlKind = "choice"
	ControlNumber ControlKind = "number"
	ControlString ControlKind = "string"
)

// ControlOption is one value of a ControlChoice.
type ControlOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ModelControl is a switch the agent's model brings. An app draws it without
// knowing what it does.
type ModelControl struct {
	Key         string          `json:"key"`
	Kind        ControlKind     `json:"kind"`
	Label       string          `json:"label"`
	Help        string          `json:"help,omitempty"`
	Command     string          `json:"command,omitempty"`
	Badge       string          `json:"badge,omitempty"`
	BadgeStyle  string          `json:"badge_style,omitempty"`
	Quick       bool            `json:"quick,omitempty"`
	Choices     []ControlOption `json:"choices,omitempty"`
	Min         *float64        `json:"min,omitempty"`
	Max         *float64        `json:"max,omitempty"`
	Step        *float64        `json:"step,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
}

// ModelOpts are changes to how the model answers. What is nil stays.
type ModelOpts struct {
	ReasoningEffort *string
	Temperature     *float64
	ClearTemp       bool
	Options         map[string]any
}

// Models answers "models": the provider's catalog.
type Models struct {
	Provider string  `json:"provider"` // the name to select one with
	Models   []Model `json:"models"`
	Free     []Model `json:"free"`
}

// Model is one of them. Prices are in dollars a token.
type Model struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Context    int     `json:"context"`
	Prompt     float64 `json:"prompt"`
	Completion float64 `json:"completion"`
	Tools      bool    `json:"tools"`
	Vision     bool    `json:"vision"`
}

// Endpoints answers "endpoints": who serves a model, best first.
type Endpoints struct {
	Endpoints []Endpoint `json:"endpoints"`
}

// Endpoint is one of them.
type Endpoint struct {
	Provider   string  `json:"provider"`
	Tag        string  `json:"tag"`
	Context    int     `json:"context"`
	Prompt     float64 `json:"prompt"`
	Completion float64 `json:"completion"`
	Speed      float64 `json:"speed"` // tokens a second, 0 when unknown
}

// Between a window that speaks and the agent behind it. An agent without these
// works too: what it says in a turn is spoken.
const (
	MethodSay   = "_axon/say"   // the agent has something to say by itself: {"text"}
	MethodSpoke = "_axon/spoke" // the window said something by itself: {"text"}
	MethodWarm  = "_axon/warm"  // a question is on its way
	MethodQuiet = "_axon/quiet" // the person wants news spoken, or not: {"quiet"}
)
