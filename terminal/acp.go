package terminal

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/view"
)

// acpBridge puts ACP's updates and the agent's own events together into one
// stream for the screen.
type acpBridge struct {
	emit func(context.Context, view.Event)
	mu   sync.Mutex
	args map[string]json.RawMessage
}

func newACPBridge(emit func(context.Context, view.Event)) *acpBridge {
	return &acpBridge{emit: emit, args: map[string]json.RawMessage{}}
}

func (a *acpBridge) update(_ string, u acp.Update) {
	switch u.Kind {
	case acp.UpdateAgent:
		a.emit(context.Background(), view.Event{Kind: view.KindToken, Text: u.Text()})
	case acp.UpdateThought:
		a.emit(context.Background(), view.Event{Kind: view.KindReasoning, Text: u.Text()})
	case acp.UpdateTool:
		a.mu.Lock()
		a.args[u.ToolCallID] = u.RawInput
		a.mu.Unlock()
	case acp.UpdateToolNews:
		a.mu.Lock()
		a.args[u.ToolCallID] = u.RawOutput
		a.mu.Unlock()
	}
}

func (a *acpBridge) extra(method string, params json.RawMessage) {
	if method != view.MethodEvent {
		return
	}
	var wrap struct {
		Event view.Event `json:"event"`
	}
	if json.Unmarshal(params, &wrap) != nil {
		return
	}
	ev := wrap.Event
	if ev.Tool != nil {
		a.mu.Lock()
		raw := a.args[ev.Tool.ID]
		switch ev.Kind {
		case view.KindToolCall:
			ev.Tool.Args = raw
		case view.KindToolResult:
			var res string
			if json.Unmarshal(raw, &res) == nil {
				ev.Tool.Result = res
			} else if len(raw) > 0 {
				ev.Tool.Result = string(raw)
			}
			delete(a.args, ev.Tool.ID)
		case view.KindToolError:
			delete(a.args, ev.Tool.ID)
		}
		a.mu.Unlock()
	}
	a.emit(context.Background(), ev)
}
