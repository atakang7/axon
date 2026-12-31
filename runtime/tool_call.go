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

// execTool runs one call without emitting events, so it is safe to call from
// several goroutines at once. A tool error comes back both as the failed
// result the model sees and as err for the caller to report.
func (a *Agent) execTool(ctx context.Context, tc ToolCall) (Msg, error) {
	name := tc.Function.Name
	t, ok := a.tool(name)
	if !ok {
		return toolFailure(tc, "tool not found"), nil
	}
	crew := a.crew()
	input := crew.prepareCall(t, coerceArgs(t.Schema, json.RawMessage(tc.Function.Arguments)))
	if msg, settled := crew.settleCall(ctx, t, tc, input); settled {
		return msg, nil
	}
	if msg, settled := a.guardCall(tc, input); settled {
		return msg, nil
	}

	began := time.Now()
	out, err := t.Fn(a.toolContext(ctx, tc), input)
	a.noteEnvResult(name, err)
	obsOut := out
	if err != nil && obsOut == "" {
		obsOut = err.Error()
	}
	crew.callDone(name, input, obsOut, err != nil, time.Since(began))
	if err != nil {
		a.repeats.record(name, tc.Function.Arguments, "error: "+err.Error())
		return toolFailure(tc, err.Error()+crew.arrived(ctx)+timeNote()+a.resultNote), err
	}
	if isWriteTool(name) {
		// A file edit changes workspace state, so re-running tests or reads
		// after an edit must never be blocked as an identical repeat.
		a.repeats.reset()
	} else {
		a.repeats.record(name, tc.Function.Arguments, out)
	}
	out, images := splitImageResult(out)
	msg := toolReply(tc, out+crew.adviceAfter(ctx, name, input, out)+timeNote()+a.resultNote)
	msg.Images = images
	msg.SentImage = crew.sentImage(name, input)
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
