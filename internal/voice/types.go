// Package voice implements `axon voice`: a voice-to-agent ecosystem assistant
// that knows every live Axon agent across the local machine and Tailscale
// network, manages them via structured actions, and speaks concise outcomes
// through OpenRouter STT/LLM/TTS.
package voice

import (
	"net/http"
	"time"
)

// Default audio & OpenRouter voice settings.
const (
	DefaultSTTModel       = "fish-audio/transcribe-2-pro:free"
	DefaultAssistantModel = "deepseek/deepseek-v4.1-flash-1214"
	DefaultTTSModel       = "fish-audio/s3-pro:free"
	DefaultVoiceID        = "933563129e564b19a115bedd57b7406a"
	DefaultCaptureRate    = 16000
	DefaultSpeakRate      = 44100
	DefaultDailyUSD       = 0.50
	DefaultMaxPerMinute   = 12
	DefaultMaxPerDay      = 400
	DefaultMaxOutTokens   = 300
	DefaultMaxSaidChars   = 1200
)

// Config configures an axon voice Service. Every zero value falls back to a
// clean default.
type Config struct {
	Hotkey         string
	Provider       string
	BaseURL        string
	APIKey         string
	STTModel       string
	AssistantModel string
	TTSModel       string
	VoiceID        string
	Language       string
	HUD            bool
	SpeedRanking   bool
	NotifyOnDone   bool
	DailyUSD       float64
	MaxPerMinute   int
	MaxPerDay      int
	DataDir        string
	Machine        string
	AppName        string
	Referer        string
	EnvToken       string
	HTTP           *http.Client
}

// WithDefaults returns a copy of c with zero fields filled from defaults.
func (c Config) WithDefaults() Config {
	if c.Hotkey == "" {
		c.Hotkey = "rctrl"
	}
	if c.BaseURL == "" {
		c.BaseURL = "https://openrouter.ai/api/v1"
	}
	if c.STTModel == "" {
		c.STTModel = DefaultSTTModel
	}
	if c.AssistantModel == "" {
		c.AssistantModel = DefaultAssistantModel
	}
	if c.TTSModel == "" {
		c.TTSModel = DefaultTTSModel
	}
	if c.VoiceID == "" {
		c.VoiceID = DefaultVoiceID
	}
	if c.DailyUSD <= 0 {
		c.DailyUSD = DefaultDailyUSD
	}
	if c.MaxPerMinute <= 0 {
		c.MaxPerMinute = DefaultMaxPerMinute
	}
	if c.MaxPerDay <= 0 {
		c.MaxPerDay = DefaultMaxPerDay
	}
	if c.AppName == "" {
		c.AppName = "axon-voice"
	}
	return c
}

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
	Project     string `json:"project,omitempty"`      // workspace/repo basename
	Cwd         string `json:"cwd,omitempty"`          // full workspace directory
	Role        string `json:"role,omitempty"`         // specialty/capability description
	Model       string `json:"model,omitempty"`        // active LLM model
	State       string `json:"state,omitempty"`        // "idle", "working", "blocked", "error"
	Busy        bool   `json:"busy,omitempty"`         // true while a turn is active
	CurrentStep string `json:"current_step,omitempty"` // what it is doing right now
	CurrentTool string `json:"current_tool,omitempty"` // active tool name, if any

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

// SpawnRequest asks a local host or remote axon-node to start a new headless
// Axon agent.
type SpawnRequest struct {
	Machine     string `json:"machine,omitempty"`
	Project     string `json:"project,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
	Role        string `json:"role,omitempty"`
	Model       string `json:"model,omitempty"`
	Mode        string `json:"mode,omitempty"`         // "default" | "agile"
	Fresh       bool   `json:"fresh,omitempty"`        // true -> start a brand-new session (-new)
	NoReasoning bool   `json:"no_reasoning,omitempty"` // true -> disable reasoning tokens (-no-reasoning)
	Prompt      string `json:"prompt,omitempty"`
}

// EventPriority ranks proactive Agent -> Voice notifications.
type EventPriority int

const (
	PrioritySilent EventPriority = iota
	PriorityNormal
	PriorityHigh
	PriorityUrgent
)

// VoiceEvent is a proactive lifecycle update emitted by an agent.
type VoiceEvent struct {
	Kind      string        `json:"kind"` // "needs_decision", "task_failed", "task_done", "progress"
	Priority  EventPriority `json:"priority"`
	AgentID   string        `json:"agent_id"`
	AgentName string        `json:"agent_name,omitempty"`
	Machine   string        `json:"machine,omitempty"`
	Summary   string        `json:"summary"`
	At        time.Time     `json:"at"`
}

// Action is one structured management step chosen by the Voice Assistant LLM.
type Action struct {
	Type      string `json:"type"`                 // dispatch, broadcast, spawn, status, interrupt, stop, decide, focus, answer
	Target    string `json:"target,omitempty"`     // agent ID, name, or filter ("all", machine name)
	Request   string `json:"request,omitempty"`    // instruction for dispatch/broadcast/spawn
	QueueMode string `json:"queue_mode,omitempty"` // wait | interrupt
	Machine   string `json:"machine,omitempty"`    // target machine for spawn
	Project   string `json:"project,omitempty"`    // project/cwd for spawn
	Role      string `json:"role,omitempty"`       // specialty for spawn
	Model     string `json:"model,omitempty"`      // optional model override for spawn
	Approve   *bool  `json:"approve,omitempty"`    // for decide
	Note      string `json:"note,omitempty"`       // optional note for decide
}

// AssistantPlan is the JSON output produced by the Voice Assistant LLM.
type AssistantPlan struct {
	Actions []Action `json:"actions,omitempty"`
	Focus   string   `json:"focus,omitempty"`
	Say     string   `json:"say,omitempty"`

	// Legacy single-target fields accepted seamlessly if a model emits them.
	Target  string `json:"target,omitempty"`
	Request string `json:"request,omitempty"`
}
