package brain

import (
	"context"
	"encoding/json"
	"strings"

	axon "github.com/atakang7/axon/v2/runtime"
	_ "github.com/atakang7/axon/v2/plug/clickhouse"
)

// spokenTurn is one utterance being answered. The runtime runs the loop; this
// is the model it talks to, and it passes what the model says on to be spoken.
type spokenTurn struct {
	brain    *Brain
	onToken  func(delta string)
	onTool   func(toolName string)
	res      TurnResult
	spoken   strings.Builder
	repaired bool // the one correction for a narrated action was used
	working  bool // tools ran since the model last spoke
}

func (t *spokenTurn) run(ctx context.Context, sess *axon.Session, said string) error {
	settings := axon.DefaultSettings()
	if t.brain.TraceSettings != nil {
		settings = t.brain.TraceSettings()
	}
	settings.Retry.MaxAttempts = 1 // StreamModel tries again itself
	a, err := axon.NewFromManifest(t.brain.agent(), axon.ManifestOptions{
		Model:       t,
		Session:     sess,
		Settings:    settings,
		ToolBundles: t.tools(),
	})
	if err != nil {
		return err
	}
	defer a.Close()
	stepRes, err := a.Step(ctx, said)
	if err == nil && strings.TrimSpace(t.spoken.String()) == "" {
		if fallback := stripActionTags(stepRes.Assistant); fallback != "" {
			t.addSpoken(fallback)
			t.say(fallback)
		}
	}
	return err
}

// tools are the brain's tools as the runtime runs them.
func (t *spokenTurn) tools() map[string][]axon.Tool {
	out := map[string][]axon.Tool{}
	for _, name := range Offers() {
		out[name] = nil // known, though this brain may be built without it
	}
	for _, spec := range t.brain.Tools() {
		name := spec.Function.Name
		out[name] = []axon.Tool{{
			Name:        name,
			Description: spec.Function.Description,
			Schema:      spec.Function.Parameters,
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				t.working = true
				t.res.ToolsUsed = append(t.res.ToolsUsed, name)
				if t.onTool != nil {
					t.onTool(name)
				}
				result, receipt := t.brain.execTool(ctx, name, string(args))
				if receipt != "" {
					t.res.Receipts = append(t.res.Receipts, receipt)
				}
				return result, nil
			},
		}}
	}
	return out
}

// Complete is one round of the model, spoken while it streams.
func (t *spokenTurn) Complete(ctx context.Context, req axon.Request) (*axon.Msg, error) {
	if t.working {
		t.working = false
		if t.onTool != nil {
			t.onTool("")
		}
	}
	msgs, tools := fromRuntime(req)
	for {
		gate := &speechGate{out: t.say}
		reply, err := t.brain.Model.StreamComplete(ctx, msgs, tools, gate.write)
		if err != nil {
			return nil, err
		}
		gate.flush()
		if reply.Content == "" {
			reply.Content = gate.text.String()
		}
		if t.narrated(reply) {
			msgs = append(msgs, reply, ChatMessage{Role: "user", Content: callItForReal})
			continue
		}

		reply.Content = stripActionTags(reply.Content)
		spoken := strings.TrimSpace(reply.Content)
		t.addSpoken(spoken)
		switch {
		case spoken == "":
		case len(reply.ToolCalls) > 0:
			t.say(" ")
		case gate.text.Len() == 0 || gate.fake:
			t.say(reply.Content) // none of it was streamed out yet
		}
		return toRuntime(reply), nil
	}
}

const callItForReal = "[SYSTEM CORRECTION: You wrote [ACTION ...] in text instead of invoking a real function tool. Nothing actually ran. Call the real tool function now, then answer naturally without writing [ACTION ...].]"

// narrated says, once a turn, that the model only wrote "[ACTION ...]" in text
// where it should have called a tool.
func (t *spokenTurn) narrated(reply ChatMessage) bool {
	if len(reply.ToolCalls) > 0 || t.repaired || !inlineActionTagRe.MatchString(reply.Content) {
		return false
	}
	t.repaired = true
	return true
}

func (t *spokenTurn) say(delta string) {
	if delta != "" && t.onToken != nil {
		t.onToken(delta)
	}
}

func (t *spokenTurn) addSpoken(s string) {
	if s == "" {
		return
	}
	if t.spoken.Len() > 0 {
		t.spoken.WriteByte(' ')
	}
	t.spoken.WriteString(s)
}

// speechGate passes one round's streamed text on to be spoken. It holds the
// first characters back until they cannot be a fake "[ACTION ...]" receipt; a
// fake one is never spoken.
type speechGate struct {
	out  func(delta string)
	text strings.Builder // everything the model streamed
	held strings.Builder
	open bool
	fake bool
}

func (g *speechGate) write(delta string) {
	if delta == "" {
		return
	}
	g.text.WriteString(delta)
	if g.fake {
		return
	}
	if g.open {
		g.out(delta)
		return
	}
	g.held.WriteString(delta)
	start := strings.ToUpper(strings.TrimLeft(g.held.String(), " \t\r\n"))
	if strings.HasPrefix(start, "[ACTION") {
		g.fake = true
		return
	}
	if len(start) >= 10 || (start != "" && !strings.HasPrefix("[ACTION", start)) {
		g.open = true
		g.out(g.held.String())
	}
}

// flush lets out a reply too short to have opened the gate.
func (g *speechGate) flush() {
	if !g.open && !g.fake {
		g.out(g.held.String())
	}
}

func fromRuntime(req axon.Request) ([]ChatMessage, []ToolSpec) {
	msgs := make([]ChatMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		out := ChatMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		for _, c := range m.ToolCalls {
			call := ToolCall{ID: c.ID, Type: "function"}
			call.Function.Name, call.Function.Arguments = c.Function.Name, c.Function.Arguments
			out.ToolCalls = append(out.ToolCalls, call)
		}
		msgs = append(msgs, out)
	}
	tools := make([]ToolSpec, 0, len(req.Tools))
	for _, t := range req.Tools {
		tools = append(tools, toolSpec(t.Name, t.Description, t.Schema))
	}
	return msgs, tools
}

func toRuntime(m ChatMessage) *axon.Msg {
	out := &axon.Msg{Role: "assistant", Content: m.Content}
	for _, c := range m.ToolCalls {
		call := axon.ToolCall{ID: c.ID, Type: "function"}
		call.Function.Name, call.Function.Arguments = c.Function.Name, c.Function.Arguments
		out.ToolCalls = append(out.ToolCalls, call)
	}
	return out
}
