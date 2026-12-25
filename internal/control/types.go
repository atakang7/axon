// Package control implements Axon's native stateful Control Plane for
// managing local and remote Axon agent workers. It replaces ad-hoc file
// polling and PID killing with a typed state machine, unique session
// allocation, immediate steer/interrupt vs. FIFO queue delivery, live
// mid-session reconfiguration, atomic teardown, and real-time SSE events.
package control

import (
	"context"
	"errors"
	"strings"
	"time"
)

var (
	ErrNotFound     = errors.New("control: agent not found")
	ErrNoFolder     = errors.New("the folder is not there")
	ErrAlreadyEnded = errors.New("control: agent already stopped")
	ErrEmptyPrompt  = errors.New("control: empty prompt")
	ErrNoHeadline   = errors.New("control: card headline required")
)

// AgentStatus is the lifecycle state of a managed agent.
type AgentStatus string

const (
	StatusStarting     AgentStatus = "starting"
	StatusIdle         AgentStatus = "idle"
	StatusWorking      AgentStatus = "working"
	StatusInterrupting AgentStatus = "interrupting"
	StatusStopped      AgentStatus = "stopped"
	StatusError        AgentStatus = "error"
	StatusWaiting      AgentStatus = "waiting" // a timer that runs, or work for a machine that is away
)

// AgentState is the live WHO/WHAT/HOW/WHY snapshot of one managed agent.
type AgentState struct {
	Kind          string      `json:"kind,omitempty"`  // KindTimer, KindLater; "" is an agent
	Key           string      `json:"key,omitempty"`   // what it was started with, if anything
	Heard         string      `json:"heard,omitempty"` // the key of the last words sent with one
	FiresAt       time.Time   `json:"fires_at,omitzero"`
	Every         string      `json:"every,omitempty"` // it comes back this often
	ID            string      `json:"id"`
	PID           int         `json:"pid,omitempty"`
	Name          string      `json:"name,omitempty"`
	Runner        string      `json:"runner,omitempty"`
	Machine       string      `json:"machine,omitempty"`
	SessionID     string      `json:"session_id,omitempty"`
	Project       string      `json:"project,omitempty"`
	Cwd           string      `json:"cwd,omitempty"`
	Role          string      `json:"role,omitempty"`
	For           string      `json:"for,omitempty"` // the agent whose work this one checks
	Model         string      `json:"model,omitempty"`
	Mode          string      `json:"mode,omitempty"`
	NoReasoning   bool        `json:"no_reasoning,omitempty"`
	ContextLimit  int         `json:"context_limit,omitempty"`
	Status        AgentStatus `json:"status"`
	CurrentStep   string      `json:"current_step,omitempty"`
	Tell          bool        `json:"tell,omitempty"` // KindLater: words that wait for somebody
	Ends          bool        `json:"ends,omitempty"` // KindLater: a stop that waits; stopping it takes it back
	CurrentTool   string      `json:"current_tool,omitempty"`
	QueueDepth    int         `json:"queue_depth,omitempty"`
	Turn          int         `json:"turn,omitempty"`
	Round         bool        `json:"round,omitempty"`  // this turn is a step of checked work: its outcome is for the user, the step is not
	Halted        bool        `json:"halted,omitempty"` // the user broke off what it was at, and it got nothing new since
	LastUserInput string      `json:"last_user_input,omitempty"`
	Look          bool        `json:"look,omitempty"`       // it is only answering a question
	Unfinished    string      `json:"unfinished,omitempty"` // all it was told for the work in progress; "" once that ended
	Note          string      `json:"note,omitempty"`       // said to it with the next prompt
	LastSummary   string      `json:"last_summary,omitempty"`
	LastReply     string      `json:"last_reply,omitempty"` // the last turn's answer, up to maxReply
	LastError     string      `json:"last_error,omitempty"`
	Instead       string      `json:"instead,omitempty"` // the runner that could carry on after LastError, if the user agrees
	GoesOn        time.Time   `json:"goes_on,omitzero"`  // when its worker's limit ends and it goes on by itself
	SignIn        string      `json:"sign_in,omitempty"` // the runner that has to work again, by the user signing in or its model answering; then it goes on before GoesOn
	Why           string      `json:"why,omitempty"`     // why Axon chose this runner; "" when it did not
	Before        string      `json:"before,omitempty"`  // the folder's copy from before the work in progress
	LastBefore    string      `json:"last_before,omitempty"`
	StartedAt     time.Time   `json:"started_at,omitzero"`
	UpdatedAt     time.Time   `json:"updated_at,omitzero"`
}

// SpawnSpec describes a new managed worker to spawn.
type SpawnSpec struct {
	Kind          string   `json:"kind,omitempty"`        // KindTimer starts a timer, KindLater keeps work for a machine that is away, "" an agent
	Key           string   `json:"key,omitempty"`         // the same work asked for twice with one key starts once
	NewProject    bool     `json:"new_project,omitempty"` // KindLater: Project does not exist yet
	Tell          SendMode `json:"tell,omitempty"`        // KindLater: InitialPrompt is for who works on Project there, sent this way
	End           string   `json:"end,omitempty"`         // KindLater: EndStop or EndTurn who works on Project there, or on anything
	Every         string   `json:"every,omitempty"`       // with Seconds: it comes back this often (timers.Often)
	Seconds       int      `json:"seconds,omitempty"`     // how long the timer runs, or (KindLater) until the work starts
	Name          string   `json:"name,omitempty"`
	Runner        string   `json:"runner,omitempty"` // "" leaves it to the record
	Want          string   `json:"want,omitempty"`   // "fast" or "cheap", when no runner is named
	Machine       string   `json:"machine,omitempty"`
	SessionID     string   `json:"session_id,omitempty"` // optional resume session ID
	Cwd           string   `json:"cwd,omitempty"`
	Project       string   `json:"project,omitempty"`
	Role          string   `json:"role,omitempty"`
	For           string   `json:"for,omitempty"` // the agent whose work this one checks
	Not           string   `json:"not,omitempty"` // a runner to take only if there is no other: who made it sees less than somebody else
	Model         string   `json:"model,omitempty"`
	Mode          string   `json:"mode,omitempty"`
	Fresh         bool     `json:"fresh,omitempty"`
	NoReasoning   bool     `json:"no_reasoning,omitempty"`
	ContextLimit  int      `json:"context_limit,omitempty"`
	InitialPrompt string   `json:"initial_prompt,omitempty"`
	Check         *Check   `json:"check,omitempty"` // have the work checked before it counts as done
	Look          bool     `json:"look,omitempty"`  // only a question about what is there: see SendRequest.Look
	Why           string   `json:"-"`               // why Axon chose the runner
	Try           bool     `json:"-"`               // it is only asked whether it can be used, and gets no work
}

// Check asks for a second agent that looks at the work, and sends it back until
// it is right.
type Check struct {
	Runner  string `json:"runner,omitempty"`  // "" leaves it to the record
	Machine string `json:"machine,omitempty"` // "" is the builder's
	Model   string `json:"model,omitempty"`
	Rounds  int    `json:"rounds,omitempty"` // default 3, most 8
}

// Normalize sanitizes placeholder values ("default", "auto", "none") so
// callers can never accidentally pass invalid model IDs to providers.
func (s SpawnSpec) Normalize() SpawnSpec {
	s.Runner = strings.ToLower(strings.TrimSpace(s.Runner))
	if s.Runner == "" {
		s.Runner = "axon"
	}
	s.Model = NormalizeModel(s.Model)
	s.Mode = strings.ToLower(strings.TrimSpace(s.Mode))
	if s.Mode != "" && s.Mode != "default" && s.Mode != "agile" {
		s.Mode = ""
	}
	return s
}

// NormalizeModel strips placeholder strings so an empty string cleanly
// inherits axon.yaml's configured default model.
func NormalizeModel(m string) string {
	m = strings.TrimSpace(m)
	switch strings.ToLower(m) {
	case "", "default", "auto", "none", "null":
		return ""
	}
	return m
}

// SendMode controls how a prompt is delivered to a busy agent.
type SendMode string

const (
	// ModeSteer interrupts any active turn immediately and pivots to the new prompt.
	ModeSteer SendMode = "steer"
	// ModeQueue appends the prompt to run cleanly after the current turn finishes.
	ModeQueue SendMode = "queue"
)

// SendRequest delivers a prompt to a managed agent.
type SendRequest struct {
	Prompt string   `json:"prompt"`
	Mode   SendMode `json:"mode,omitempty"` // defaults to ModeSteer
	// Key names these words: said again because the answer was lost, they are
	// heard once.
	Key string `json:"key,omitempty"`
	on  string // the result these words are about
	// Continues says that this goes on with the last piece of work, such as
	// the next round of a cycle: both are shown, and undone, as one.
	Continues bool `json:"continues,omitempty"`
	// About is the work itself, when Prompt says more than that.
	About string `json:"about,omitempty"`
	// Round says that this is a step of checked work.
	Round bool `json:"round,omitempty"`
	// Wrong says that the agent's last piece of work was not right.
	Wrong bool `json:"wrong,omitempty"`
	// Look says that this only asks something. Nothing is changed for it, so
	// it waits for nobody and stops nobody.
	Look bool `json:"look,omitempty"`
}

// SendResult reports how a SendRequest was accepted.
type SendResult struct {
	AgentID     string   `json:"agent_id"`
	Mode        SendMode `json:"mode"`
	Interrupted bool     `json:"interrupted,omitempty"`
	QueueDepth  int      `json:"queue_depth"`
}

// ConfigPatch updates a running worker's configuration live mid-session.
type ConfigPatch struct {
	Model        *string `json:"model,omitempty"`
	Mode         *string `json:"mode,omitempty"`
	NoReasoning  *bool   `json:"no_reasoning,omitempty"`
	ContextLimit *int    `json:"context_limit,omitempty"`
	Seconds      *int    `json:"seconds,omitempty"` // for what waits for its time: from now until then
}

// EventKind identifies a real-time fleet lifecycle event.
type EventKind string

const (
	EventAgentStarted EventKind = "agent_started"
	EventTurnStarted  EventKind = "turn_started"
	EventToolStarted  EventKind = "tool_started"
	EventToolFinished EventKind = "tool_finished"
	EventTurnDone     EventKind = "turn_done"
	EventAgentError   EventKind = "agent_error"
	EventConfigured   EventKind = "configured"
	EventAgentStopped EventKind = "agent_stopped"
	EventAgentFree    EventKind = "agent_free" // it has nothing left to do
)

// FleetEvent is pushed to subscribers in real time (zero file polling).
type FleetEvent struct {
	Kind    EventKind `json:"kind"`
	AgentID string    `json:"agent_id"`
	Machine string    `json:"machine,omitempty"`
	Summary string    `json:"summary,omitempty"`
	Detail  string    `json:"detail,omitempty"`
	At      time.Time `json:"at"`
}

// ControlPlane is the unified stateful interface for controlling Axon agents
// locally and across Tailscale nodes.
type ControlPlane interface {
	List(ctx context.Context) ([]AgentState, error)
	Get(ctx context.Context, agentID string) (AgentState, error)
	Spawn(ctx context.Context, spec SpawnSpec) (AgentState, error)
	Send(ctx context.Context, agentID string, req SendRequest) (SendResult, error)
	Interrupt(ctx context.Context, agentID string) error
	Configure(ctx context.Context, agentID string, patch ConfigPatch) (AgentState, error)
	Stop(ctx context.Context, agentID string) error
	Subscribe(ctx context.Context) (<-chan FleetEvent, error)
	PublishCard(ctx context.Context, card WorkCard) (WorkCard, error)
	ListCards(ctx context.Context, openOnly bool) ([]WorkCard, error)
	ReplyCard(ctx context.Context, cardID string, reply CardReply) (WorkCard, error)
}

// WorkerHandle is the runtime handle owned by Manager for one active agent
// (backed either by an in-process *axon.Agent or a managed OS worker process).
type WorkerHandle interface {
	PID() int
	Step(ctx context.Context, prompt string, onTool func(name string)) (string, error)
	Configure(patch ConfigPatch) error
	Close() error
}

// SessionHandle is a WorkerHandle whose runner names its own session (a Claude
// session, a Codex thread). The Manager saves that id, so the conversation
// continues after the daemon restarts.
type SessionHandle interface {
	RunnerSessionID() string
}

// Looker is a WorkerHandle that can promise to change nothing. The promise is
// kept by the tools it leaves the agent, not by asking the agent to behave.
type Looker interface {
	Look(only bool) // from the next Step on
}

// WorkerFactory creates a live WorkerHandle for a normalized SpawnSpec and
// unique SessionID. Returning an error aborts Spawn cleanly with zero leaks.
type WorkerFactory func(ctx context.Context, spec SpawnSpec, sessionID string) (WorkerHandle, error)
