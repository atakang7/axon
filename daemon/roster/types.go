// Package roster is who is working: the card each running agent publishes, the
// folder those cards live in, and the way to send one of those agents a message.
package roster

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
