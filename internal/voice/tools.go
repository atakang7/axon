package voice

import "encoding/json"

// ToolCall represents one OpenAI/OpenRouter tool invocation emitted by the
// voice model.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// ChatMessage is one turn in the voice tool-calling loop.
type ChatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// VoicePrefs stores live companion preferences (notifications mute + pinned vibe).
type VoicePrefs struct {
	NotificationsMuted bool   `json:"notifications_muted,omitempty"`
	Style              string `json:"style,omitempty"`
}

// TurnResult summarizes one completed agentic voice turn.
type TurnResult struct {
	Spoken    string
	ToolsUsed []string
	Receipts  []string
}

func errJSON(err error) string {
	b, _ := json.Marshal(map[string]string{"error": err.Error()})
	return string(b)
}
