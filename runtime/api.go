package axon

import (
	"context"
	"errors"
)

// api.go — public library API for embedding axon in Go programs.
// Monolithic engine: no configuration of its own, embedder provides model, system prompt, and allowed tools.
// Listed means allowed: Config.Builtins selects built-in tool capabilities; empty means no built-in tools.
// Concurrency: Step/Run/Reset must not be called concurrently; Interrupt is goroutine-safe.

// OpenAI builds a Model for any OpenAI-compatible endpoint.
func OpenAI(cfg ClientConfig) (Model, error) { return NewClient(cfg) }

// toolSpecs projects tools to their model-visible surface (name, description, schema only).
func toolSpecs(tools []Tool) []ToolSpec {
	specs := make([]ToolSpec, len(tools))
	for i, t := range tools {
		specs[i] = ToolSpec{Name: t.Name, Description: t.Description, Schema: t.Schema}
	}
	return specs
}

// Sentinel errors; wrap with %w, check with errors.Is at boundary.
var (
	ErrNoModel        = errors.New("agent: Config.Model is required")
	ErrNoSystemPrompt = errors.New("agent: Config.SystemPrompt is required")
	ErrToolNotFound   = errors.New("agent: tool not found")
	ErrUnknownTool    = errors.New("agent: unknown tool")
	ErrDuplicateTool  = errors.New("agent: duplicate tool name")
	ErrInvalidTool    = errors.New("agent: invalid tool")
	ErrInterrupted    = errors.New("agent: turn interrupted")
	ErrMaxIterations  = errors.New("agent: max iterations reached")
)

// Config is the contract for constructing an Agent. Model and SystemPrompt are required.
type Config struct {
	Model Model

	// Name, Version, and AgentVersion say who the agent is in its traces.
	Name, Version, AgentVersion string

	// Traces, when set, gets a span for every turn, model call and tool call.
	// It is closed with the agent.
	Traces TraceStore

	// Approve, when set, is asked before every tool call. An error is a no, and
	// the model is told why.
	Approve func(ctx context.Context, tc ToolCall) error

	// Runner, when set, is the place the tools work in.
	Runner CommandRunner

	SystemPrompt string

	Tools []Tool

	// Builtins names the runtime's built-in tools to enable (listed means
	// allowed; empty gives the agent no built-in tools). Accepted capability
	// names: read, edit, write, shell, screenshot, view_image, grep, glob,
	// git_checkpoint, todo_write, memory, goal (or exact tool
	// names read_file, write_file, bash, bash_output, kill_shell).
	Builtins []string

	// Nudges are the agent's declarative "when this moment happens, say that"
	// rules (usually loaded from axon.yaml). Empty means no nudges.
	Nudges []Nudge

	// Pruner decides checkpoints: which older tool results stay in context.
	// nil means the main model decides, which is the default and usually the
	// cheapest, since its prompt prefix is already cached. Set it only to a
	// model you trust to judge relevance. See WORKING_CONTEXT.md.
	Pruner Model

	// Explorer, when set, backs the explore tool: a cheaper, read-only model
	// that answers questions about the repository with facts whose quotes are
	// checked against the files. It never decides anything. nil means no
	// explore tool.
	Explorer Model

	// Explorers are more explorer models, tried after Explorer in turn: free
	// models rate-limit and fail often, so one that fails or does not report
	// hands the question to the next. See ROLES.md.
	Explorers []Model

	// TitleModel, when set, is asked to name the session from the first
	// user message. When nil, the deterministic deriveTitle truncation is
	// used instead. The call is best-effort: any error or empty reply
	// falls back to deriveTitle, so a title model that misbehaves cannot
	// break a turn.
	TitleModel Model

	Cwd string

	Session *Session

	OnEvent func(ctx context.Context, e Event)

	// OnActivity, when set, hears what the agent is doing whenever that
	// changes, for showing it outside this process. Calls never overlap.
	OnActivity func(Activity)

	MCPServers []MCPServer

	Settings Settings

	// MaxIterations bounds how many model calls one Step may make before the
	// loop gives up and returns ErrMaxIterations. Zero means unbounded, which
	// is the right default interactively — a human is watching and can
	// interrupt. Unattended embedders (batch jobs, benchmark harnesses) should
	// always set it: without a bound, a model that keeps calling tools without
	// ever answering will spend the caller's budget until the process is
	// killed by something else.
	MaxIterations int

	// ResultNote, when set, is appended to every tool result: a short
	// standing reminder (a thinking format, a mode's rules) that small models
	// follow far better there than in a system prompt they drift from.
	ResultNote string
}

// InputFunc supplies user input to Run. Returns (line, true) per turn, (_, false) when exhausted.
type InputFunc func() (string, bool)

// StepResult summarizes one Step call: final assistant text, tool calls made, turn counter.
type StepResult struct {
	Assistant string
	ToolCalls []ToolCall
	Turn      int
}

// Session returns the agent's current Session.
func (a *Agent) Session() *Session { return a.session }

// SessionPath returns the name the session store gave the current session (a
// path, in a file store), "" when it lives in memory.
func (a *Agent) SessionPath() string {
	if a.session == nil {
		return ""
	}
	return a.session.Path()
}
