package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/terminal/ui"
)

// acpBridge translates ACP updates and _axon/event notifications into ui.Bridge
// calls so the terminal UI receives the exact same events over ACP as it did
// from an in-process callback.
type acpBridge struct {
	ui   *ui.Bridge
	mu   sync.Mutex
	args map[string]json.RawMessage
}

func newACPBridge(b *ui.Bridge) *acpBridge {
	return &acpBridge{ui: b, args: map[string]json.RawMessage{}}
}

func (a *acpBridge) update(_ string, u acp.Update) {
	switch u.Kind {
	case acp.UpdateAgent:
		a.ui.Emit(context.Background(), axon.Event{Kind: axon.KindToken, Text: u.Text()})
	case acp.UpdateThought:
		a.ui.Emit(context.Background(), axon.Event{Kind: axon.KindReasoning, Text: u.Text()})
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
	if method != "_axon/event" {
		return
	}
	var wrap struct {
		Event struct {
			Kind    string            `json:"kind"`
			Turn    int               `json:"turn"`
			Time    time.Time         `json:"time"`
			Text    string            `json:"text"`
			Tool    *axon.ToolEvent   `json:"tool"`
			Prune   *axon.PruneInfo   `json:"prune"`
			Usage   *axon.UsageInfo   `json:"usage"`
			Session *axon.SessionInfo `json:"session"`
			Error   string            `json:"error"`
		} `json:"event"`
	}
	if json.Unmarshal(params, &wrap) != nil {
		return
	}
	kind := parseKind(wrap.Event.Kind)
	if kind == axon.KindUnknown {
		return
	}
	ev := axon.Event{
		Kind:    kind,
		Turn:    wrap.Event.Turn,
		Time:    wrap.Event.Time,
		Text:    wrap.Event.Text,
		Tool:    wrap.Event.Tool,
		Prune:   wrap.Event.Prune,
		Usage:   wrap.Event.Usage,
		Session: wrap.Event.Session,
	}
	if wrap.Event.Error != "" {
		ev.Err = errors.New(wrap.Event.Error)
	}
	if ev.Tool != nil {
		a.mu.Lock()
		raw := a.args[ev.Tool.ID]
		switch kind {
		case axon.KindToolCall:
			ev.Tool.Args = raw
		case axon.KindToolResult:
			var res string
			if json.Unmarshal(raw, &res) == nil {
				ev.Tool.Result = res
			} else if len(raw) > 0 {
				ev.Tool.Result = string(raw)
			}
			delete(a.args, ev.Tool.ID)
		case axon.KindToolError:
			delete(a.args, ev.Tool.ID)
		}
		a.mu.Unlock()
	}
	a.ui.Emit(context.Background(), ev)
}

var kindByName = map[string]axon.Kind{
	"session_start":  axon.KindSessionStart,
	"user_input":     axon.KindUserInput,
	"turn_start":     axon.KindTurnStart,
	"api_call":       axon.KindAPICall,
	"token":          axon.KindToken,
	"reasoning":      axon.KindReasoning,
	"assistant_end":  axon.KindAssistantEnd,
	"tool_arg_delta": axon.KindToolArgDelta,
	"tool_call":      axon.KindToolCall,
	"tool_result":    axon.KindToolResult,
	"tool_error":     axon.KindToolError,
	"usage":          axon.KindUsage,
	"turn_end":       axon.KindTurnEnd,
	"prune_start":    axon.KindPruneStart,
	"prune_end":      axon.KindPruneEnd,
	"info":           axon.KindInfo,
	"error":          axon.KindError,
	"session_end":    axon.KindSessionEnd,
	"tool_progress":  axon.KindToolProgress,
}

func parseKind(s string) axon.Kind {
	return kindByName[s]
}
