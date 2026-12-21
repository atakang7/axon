package voice

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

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

// ToolSpec defines one OpenAI-compatible tool schema offered to the voice model.
type ToolSpec struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

// ToolChatModel is the narrow model port used by ToolDriver so tests can drive
// multi-turn tool-calling flows offline and production plugs straight into
// OpenRouter.
type ToolChatModel interface {
	Complete(ctx context.Context, messages []ChatMessage, tools []ToolSpec) (ChatMessage, error)
}

// VoicePrefs stores live companion preferences (notifications mute + pinned vibe).
type VoicePrefs struct {
	NotificationsMuted bool   `json:"notifications_muted,omitempty"`
	Style              string `json:"style,omitempty"`
}

// ToolDriver runs the native agentic Voice loop:
//   - Pure chat -> 0 tool calls -> speaks immediately in 1 fast turn.
//   - Control requests -> calls real ControlPlane tools -> sees verified
//     outcomes -> speaks naturally reflecting 100% reality.
type ToolDriver struct {
	Model   ToolChatModel
	Control control.ControlPlane
	Memory  *CompanionMemory
	Persona func(VoicePrefs) string

	GetPrefs  func() VoicePrefs
	SavePrefs func(VoicePrefs)
}

// ControlTools returns the 7 native ControlPlane + preference tools offered to
// the voice model.
func ControlTools() []ToolSpec {
	mk := func(name, desc string, props map[string]any, req ...string) ToolSpec {
		var t ToolSpec
		t.Type = "function"
		t.Function.Name = name
		t.Function.Description = desc
		params := map[string]any{"type": "object", "properties": props}
		if len(req) > 0 {
			params["required"] = req
		}
		t.Function.Parameters = params
		return t
	}
	return []ToolSpec{
		mk("list_agents", "List all live Axon agents with their status, current tool, session ID, and last summary.", map[string]any{}),
		mk("spawn_agent", "Spawn a brand-new Axon worker with a unique fresh session.", map[string]any{
			"name":         map[string]any{"type": "string", "description": "Friendly worker name"},
			"machine":      map[string]any{"type": "string", "description": "Target machine (e.g. zperson, lab)"},
			"cwd":          map[string]any{"type": "string", "description": "Workspace folder path"},
			"project":      map[string]any{"type": "string", "description": "Project/folder name"},
			"model":        map[string]any{"type": "string", "description": "Optional real model ID (omit for default)"},
			"mode":         map[string]any{"type": "string", "enum": []string{"default", "agile"}},
			"no_reasoning": map[string]any{"type": "boolean", "description": "Disable reasoning tokens at API level"},
			"prompt":       map[string]any{"type": "string", "description": "Initial instruction for the worker"},
		}, "prompt"),
		mk("send_to_agent", "Send an instruction to a live agent. Use mode='steer' to interrupt and pivot immediately, or 'queue' to run after its current turn.", map[string]any{
			"agent_id": map[string]any{"type": "string", "description": "Agent ID, name, or PID"},
			"prompt":   map[string]any{"type": "string", "description": "Instruction to send"},
			"mode":     map[string]any{"type": "string", "enum": []string{"steer", "queue"}},
		}, "agent_id", "prompt"),
		mk("interrupt_agent", "Cancel a live agent's active turn without stopping the worker.", map[string]any{
			"agent_id": map[string]any{"type": "string"},
		}, "agent_id"),
		mk("configure_agent", "Live-reconfigure a running worker's model, mode, or reasoning without restarting.", map[string]any{
			"agent_id":     map[string]any{"type": "string"},
			"model":        map[string]any{"type": "string"},
			"mode":         map[string]any{"type": "string", "enum": []string{"default", "agile"}},
			"no_reasoning": map[string]any{"type": "boolean"},
		}, "agent_id"),
		mk("stop_agent", "Stop one worker by ID/name/PID, or 'all' to shut down every worker immediately.", map[string]any{
			"agent_id": map[string]any{"type": "string", "description": "Agent ID, name, PID, or 'all'"},
		}, "agent_id"),
		mk("voice_prefs", "Mute/unmute proactive agent notifications or pin/reset your voice vibe.", map[string]any{
			"mute":  map[string]any{"type": "boolean"},
			"style": map[string]any{"type": "string", "description": "New vibe (e.g. flirty, playful) or 'default' to reset"},
		}),
	}
}

// TurnResult summarizes one completed agentic voice turn.
type TurnResult struct {
	Spoken    string
	ToolsUsed []string
	Receipts  []string
}

// Handle runs one full user utterance through the native tool-calling loop,
// keeping the natural talking style while grounding every action in verified
// ControlPlane tool results.
func (d *ToolDriver) Handle(ctx context.Context, said string) (TurnResult, error) {
	said = strings.TrimSpace(said)
	if said == "" {
		return TurnResult{}, nil
	}
	prefs := VoicePrefs{}
	if d.GetPrefs != nil {
		prefs = d.GetPrefs()
	}
	sys := Persona
	if d.Persona != nil {
		sys = d.Persona(prefs)
	}
	if d.Memory != nil {
		sys += "\n\n" + d.Memory.FormatContext(time.Now())
	}

	msgs := []ChatMessage{{Role: "system", Content: sys}}
	if d.Memory != nil {
		for _, t := range d.Memory.RecentTurns() {
			role := "assistant"
			if t.Speaker == "User" {
				role = "user"
			}
			msgs = append(msgs, ChatMessage{Role: role, Content: t.Text})
		}
		d.Memory.Record(time.Now(), "User", said)
	}
	msgs = append(msgs, ChatMessage{Role: "user", Content: said})

	tools := ControlTools()
	var res TurnResult

	const maxRounds = 6
	for range maxRounds {
		reply, err := d.Model.Complete(ctx, msgs, tools)
		if err != nil {
			return res, err
		}
		msgs = append(msgs, reply)
		if len(reply.ToolCalls) == 0 {
			res.Spoken = strings.TrimSpace(reply.Content)
			break
		}
		for _, tc := range reply.ToolCalls {
			res.ToolsUsed = append(res.ToolsUsed, tc.Function.Name)
			out, receipt := d.execTool(ctx, tc.Function.Name, tc.Function.Arguments)
			if receipt != "" {
				res.Receipts = append(res.Receipts, receipt)
			}
			msgs = append(msgs, ChatMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    out,
			})
		}
	}

	if d.Memory != nil {
		if len(res.Receipts) > 0 {
			d.Memory.Record(time.Now(), "Axon", "[ACTION EXECUTED] "+strings.Join(res.Receipts, "; "))
		}
		if res.Spoken != "" {
			d.Memory.Record(time.Now(), "Axon Voice", res.Spoken)
		}
	}
	return res, nil
}

func (d *ToolDriver) execTool(ctx context.Context, name, rawArgs string) (string, string) {
	if d.Control == nil && name != "voice_prefs" {
		return `{"error":"control plane unavailable"}`, name + " failed: no control plane"
	}
	switch name {
	case "list_agents":
		list, err := d.Control.List(ctx)
		if err != nil {
			return errJSON(err), "list_agents failed"
		}
		b, _ := json.Marshal(list)
		return string(b), fmt.Sprintf("listed %d agent(s)", len(list))

	case "spawn_agent":
		var in struct {
			Name        string `json:"name"`
			Machine     string `json:"machine"`
			Cwd         string `json:"cwd"`
			Project     string `json:"project"`
			Model       string `json:"model"`
			Mode        string `json:"mode"`
			NoReasoning bool   `json:"no_reasoning"`
			Prompt      string `json:"prompt"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return errJSON(err), "spawn_agent bad args"
		}
		st, err := d.Control.Spawn(ctx, control.SpawnSpec{
			Name:          in.Name,
			Machine:       in.Machine,
			Cwd:           in.Cwd,
			Project:       in.Project,
			Model:         in.Model,
			Mode:          in.Mode,
			Fresh:         true,
			NoReasoning:   in.NoReasoning,
			InitialPrompt: in.Prompt,
		})
		if err != nil {
			return errJSON(err), "spawn FAILED: " + err.Error()
		}
		b, _ := json.Marshal(st)
		return string(b), fmt.Sprintf("spawned %s (session=%s)", st.ID, st.SessionID)

	case "send_to_agent":
		var in struct {
			AgentID string `json:"agent_id"`
			Prompt  string `json:"prompt"`
			Mode    string `json:"mode"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return errJSON(err), "send_to_agent bad args"
		}
		mode := control.SendMode(in.Mode)
		if mode == "" {
			mode = control.ModeSteer
		}
		res, err := d.Control.Send(ctx, in.AgentID, control.SendRequest{Prompt: in.Prompt, Mode: mode})
		if err != nil {
			return errJSON(err), "send FAILED: " + err.Error()
		}
		b, _ := json.Marshal(res)
		return string(b), fmt.Sprintf("sent (%s) to %s", res.Mode, res.AgentID)

	case "interrupt_agent":
		var in struct {
			AgentID string `json:"agent_id"`
		}
		_ = json.Unmarshal([]byte(rawArgs), &in)
		if err := d.Control.Interrupt(ctx, in.AgentID); err != nil {
			return errJSON(err), "interrupt FAILED: " + err.Error()
		}
		return `{"ok":true}`, "interrupted " + in.AgentID

	case "configure_agent":
		var in struct {
			AgentID     string  `json:"agent_id"`
			Model       *string `json:"model"`
			Mode        *string `json:"mode"`
			NoReasoning *bool   `json:"no_reasoning"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return errJSON(err), "configure_agent bad args"
		}
		st, err := d.Control.Configure(ctx, in.AgentID, control.ConfigPatch{
			Model:       in.Model,
			Mode:        in.Mode,
			NoReasoning: in.NoReasoning,
		})
		if err != nil {
			return errJSON(err), "configure FAILED: " + err.Error()
		}
		b, _ := json.Marshal(st)
		return string(b), fmt.Sprintf("configured %s (no_reasoning=%v mode=%s)", st.ID, st.NoReasoning, st.Mode)

	case "stop_agent":
		var in struct {
			AgentID string `json:"agent_id"`
		}
		_ = json.Unmarshal([]byte(rawArgs), &in)
		target := in.AgentID
		if target == "" {
			target = "all"
		}
		if err := d.Control.Stop(ctx, target); err != nil {
			return errJSON(err), "stop FAILED: " + err.Error()
		}
		return `{"ok":true}`, "stopped " + target

	case "voice_prefs":
		var in struct {
			Mute  *bool   `json:"mute"`
			Style *string `json:"style"`
		}
		_ = json.Unmarshal([]byte(rawArgs), &in)
		p := VoicePrefs{}
		if d.GetPrefs != nil {
			p = d.GetPrefs()
		}
		if in.Mute != nil {
			p.NotificationsMuted = *in.Mute
		}
		if in.Style != nil {
			s := strings.TrimSpace(*in.Style)
			if strings.EqualFold(s, "default") || strings.EqualFold(s, "reset") {
				p.Style = ""
			} else {
				p.Style = s
			}
		}
		if d.SavePrefs != nil {
			d.SavePrefs(p)
		}
		b, _ := json.Marshal(p)
		return string(b), fmt.Sprintf("updated voice_prefs (muted=%v style=%q)", p.NotificationsMuted, p.Style)

	default:
		return `{"error":"unknown tool"}`, "unknown tool " + name
	}
}

func errJSON(err error) string {
	b, _ := json.Marshal(map[string]string{"error": err.Error()})
	return string(b)
}
