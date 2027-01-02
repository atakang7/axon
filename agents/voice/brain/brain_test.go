package brain

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/atakang7/axon/acp/home"
	"github.com/atakang7/axon/agents/voice/tools"
)

// fullDisk is a daemon that can start nothing.
type fullDisk struct{ home.Fleet }

func (fullDisk) Spawn(context.Context, home.SpawnSpec) (home.AgentState, error) {
	return home.AgentState{}, errors.New("disk full")
}

// The brain must hear the real reason a start failed, so it can say so.
func TestFailedStartReachesTheBrain(t *testing.T) {
	heard := ""
	model := &scriptedStreamModel{fn: func(msgs []ChatMessage, say func(string)) ChatMessage {
		if last := msgs[len(msgs)-1]; last.Role == "tool" {
			heard = last.Content
			say("It didn't start.")
			return ChatMessage{Role: "assistant", Content: "It didn't start."}
		}
		call := ToolCall{ID: "1", Type: "function"}
		call.Function.Name, call.Function.Arguments = "fleet_agents", `{"action":"spawn","prompt":"build a site"}`
		return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{call}}
	}}
	b := &Brain{Model: model, Fleet: &tools.Coordinator{Local: fullDisk{}}}
	res, err := b.HandleStream(context.Background(), "build me a site", nil, nil)
	if err != nil || !strings.Contains(heard, "disk full") || res.Spoken != "It didn't start." {
		t.Fatalf("heard %q, said %+v, %v", heard, res, err)
	}
}
