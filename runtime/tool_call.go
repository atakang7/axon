package axon

import (
	"context"
	"encoding/json"
	"time"
)

func (a *Agent) runTool(ctx context.Context, tc ToolCall) Msg {
	return a.runToolGroup(ctx, []ToolCall{tc})[0]
}

func (a *Agent) tool(name string) (Tool, bool) {
	for _, t := range a.tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

func (a *Agent) hasTool(name string) bool {
	_, ok := a.tool(name)
	return ok
}

// execUntraced runs one call without emitting events, so it is safe to call from
// several goroutines at once. A tool error comes back both as the failed
// result the model sees and as err for the caller to report.
func (a *Agent) execUntraced(ctx context.Context, tc ToolCall) (Msg, error) {
	name := tc.Function.Name
	t, ok := a.tool(name)
	if !ok {
		return toolFailure(tc, "tool not found"), nil
	}
	input := coerceArgs(t.Schema, json.RawMessage(tc.Function.Arguments))
	if t.gate != nil {
		var settled *Msg
		if input, settled = t.gate.before(ctx, tc, input); settled != nil {
			return *settled, nil
		}
	}
	if msg, settled := a.guardCall(tc, input); settled {
		return msg, nil
	}
	if a.approve != nil {
		asked := tc
		asked.Function.Arguments = string(input)
		if err := a.approve(ctx, asked); err != nil {
			return toolFailure(tc, err.Error()), err
		}
	}

	began := time.Now()
	out, err := t.Fn(a.toolContext(ctx, tc), input)
	obsOut := out
	if err != nil && obsOut == "" {
		obsOut = err.Error()
	}
	a.watch.observe(name, input, obsOut, err != nil, time.Since(began))
	if err != nil {
		a.repeats.record(name, tc.Function.Arguments, "error: "+err.Error())
		return toolFailure(tc, err.Error()+a.sayFor(MomentAfterToolCall, nil)+timeNote()+a.resultNote), err
	}
	if isWriteTool(name) {
		// A file edit changes workspace state, so re-running tests or reads
		// after an edit must never be blocked as an identical repeat.
		a.repeats.reset()
	} else {
		a.repeats.record(name, tc.Function.Arguments, out)
	}
	out, images := splitImageResult(out)
	msg := toolReply(tc, out+a.adviceAfter(name, input, out)+timeNote()+a.resultNote)
	msg.Images = images
	msg.SentImage = t.gate != nil && t.gate.showsImage != nil && t.gate.showsImage(input)
	return msg, nil
}

func toolReply(tc ToolCall, content string) Msg {
	return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: content}
}

func toolFailure(tc ToolCall, content string) Msg {
	m := toolReply(tc, content)
	m.ToolFailed = true
	return m
}
