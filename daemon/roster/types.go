// Package roster is who is working: the card each running agent publishes, the
// folder those cards live in, and the way to send one of those agents a message.
package roster

import "time"

// AgentCard is the live WHO/WHAT/HOW/WHY telemetry published by every Axon
// agent (local or remote) to its machine's daemon so `axon voice` and any
// observer knows who each agent is, what it is doing, how it is progressing,
// and why it is running.
type AgentCard struct {
	// WHO
	ID        string `json:"id"`                   // e.g. "zperson:18420" or "lab:9012"
	PID       int    `json:"pid,omitempty"`        // OS PID on its host
	Name      string `json:"name,omitempty"`       // friendly name (e.g. "axon", "video-factory")
	Machine   string `json:"machine,omitempty"`    // host/node name
	Surface   string `json:"surface,omitempty"`    // "tui", "vscode", "acp", "headless"
	SessionID string `json:"session_id,omitempty"` // active session ID

	// WHAT
	Project       string    `json:"project,omitempty"`         // workspace/repo basename
	Cwd           string    `json:"cwd,omitempty"`             // full workspace directory
	Role          string    `json:"role,omitempty"`            // specialty/capability description
	Model         string    `json:"model,omitempty"`           // active LLM model
	State         string    `json:"state,omitempty"`           // starting, working, needs_you, idle, done, failed, unknown
	Busy          bool      `json:"busy,omitempty"`            // true while a turn is active
	CurrentStep   string    `json:"current_step,omitempty"`    // what it is doing right now
	StepStartedAt time.Time `json:"step_started_at,omitempty"` // when CurrentStep began
	CurrentTool   string    `json:"current_tool,omitempty"`    // active tool name, if any
	QuestionID    string    `json:"question_id,omitempty"`     // pending permission question ID
	Question      string    `json:"question,omitempty"`        // short scrubbed permission question
	Reason        string    `json:"reason,omitempty"`          // one-line reason when failed/unknown
	TraceID       string    `json:"trace_id,omitempty"`        // active trace ID

	// HOW
	Turn             int       `json:"turn,omitempty"`
	Requests         int       `json:"requests,omitempty"`
	PromptTokens     int       `json:"prompt_tokens,omitempty"`
	CompletionTokens int       `json:"completion_tokens,omitempty"`
	CostUSD          float64   `json:"cost_usd,omitempty"`
	StartedAt        time.Time `json:"started_at,omitempty"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`

	// WHY
	Topic         string `json:"topic,omitempty"`           // session title / goal
	LastUserInput string `json:"last_user_input,omitempty"` // latest user prompt/goal
	LastSummary   string `json:"last_summary,omitempty"`    // concise outcome of last turn
	PendingGate   string `json:"pending_gate,omitempty"`    // non-empty when waiting for approval/decision
}

// CommandType identifies a management command delivered to an agent.
type CommandType string

const (
	CmdDispatch  CommandType = "dispatch"
	CmdInterrupt CommandType = "interrupt"
	CmdStop      CommandType = "stop"
	CmdDecide    CommandType = "decide"
	CmdFocus     CommandType = "focus"
)

// VoiceCommand is a structured instruction delivered to an agent's inbox.
type VoiceCommand struct {
	Type      CommandType `json:"type,omitempty"`       // defaults to CmdDispatch when empty
	Text      string      `json:"text,omitempty"`       // user instruction / note
	QueueMode string      `json:"queue_mode,omitempty"` // "wait" | "interrupt"
	Approve   *bool       `json:"approve,omitempty"`    // for CmdDecide
	Reply     string      `json:"reply,omitempty"`      // local path for async reply file
}
