package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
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
	input := a.routeArgs(t, tc)
	if msg, settled := a.settleUnrun(ctx, t, tc, input); settled {
		return msg, nil
	}

	began := time.Now()
	out, err := t.Fn(a.toolContext(ctx, tc), input)
	a.noteEnvResult(name, err)
	obsOut := out
	if err != nil && obsOut == "" {
		obsOut = err.Error()
	}
	a.watch.observe(name, input, obsOut, err != nil, time.Since(began))
	if err != nil {
		a.repeats.record(name, tc.Function.Arguments, "error: "+err.Error())
		return toolFailure(tc, err.Error()+a.brotherAnswer(ctx, false)+timeNote()+a.resultNote), err
	}
	if isWriteTool(name) {
		// A file edit changes workspace state, so re-running tests or reads
		// after an edit must never be blocked as an identical repeat.
		a.repeats.reset()
	} else {
		a.repeats.record(name, tc.Function.Arguments, out)
	}
	out, images := splitImageResult(out)
	msg := toolReply(tc, out+a.resultNudge(name, input, out)+a.watch.liveNote()+a.brotherAnswer(ctx, false)+timeNote()+a.resultNote)
	msg.Images = images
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

// routeArgs turns the model's arguments into what the tool runs with: types
// coerced, the contract and fresh screenshots attached for the judges.
func (a *Agent) routeArgs(t Tool, tc ToolCall) json.RawMessage {
	input := coerceArgs(t.Schema, json.RawMessage(tc.Function.Arguments))
	routed := a.routeCouncil(t.Name, a.attachContract(t.Name, input))
	if string(routed) != string(input) {
		a.recordArgs(tc.ID, routed)
	}
	return a.routeBrother(t.Name, routed)
}

// recordArgs persists auto-attached screenshot artifacts on the recorded tool
// call so team_gate and reviewState recognize that the screenshot was sent.
func (a *Agent) recordArgs(id string, args json.RawMessage) {
	if a.session == nil {
		return
	}
	for i := len(a.session.Messages) - 1; i >= 0; i-- {
		if a.session.Messages[i].Role != "assistant" {
			continue
		}
		calls := a.session.Messages[i].ToolCalls
		for j := range calls {
			if calls[j].ID == id {
				calls[j].Function.Arguments = string(args)
				return
			}
		}
		return
	}
}

// settleUnrun answers a call that must not run now: a judge that is over
// budget, down, busy or already answering in the background, or a blocked
// repeat. The checks run in order; the first that applies wins.
func (a *Agent) settleUnrun(ctx context.Context, t Tool, tc ToolCall, input json.RawMessage) (Msg, bool) {
	if isCouncilTool(t.Name) && a.councilCount() >= a.councilBudget() {
		return toolFailure(tc, fmt.Sprintf("council budget reached (%d reviews this run). Decide from what they already said, run the tests, and finish.", a.councilBudget())), true
	}
	if isBrotherTool(t.Name) {
		if msg, settled := a.settleBrother(ctx, t, tc, input); settled {
			return msg, true
		}
	}
	return a.guardCall(tc, input)
}

func (a *Agent) settleBrother(ctx context.Context, t Tool, tc ToolCall, input json.RawMessage) (Msg, bool) {
	fromMemory := strings.HasPrefix(tc.ID, "memory-")
	if !fromMemory && a.watch.brotherDown() {
		return toolFailure(tc, "brother is down this run (it failed after its own retries)."), true
	}
	// new_chat: one independent job in a chat of its own (a workflow's item,
	// batch or session). It is neither the run's bar nor a follow-up, so it
	// is not backgrounded, never answered with another call's reply, and
	// not counted against the coding budget.
	freshChat := newChatCall(input)
	if !freshChat && !fromMemory && a.judgeCount(isBrotherTool) >= a.brotherBudget() {
		return toolFailure(tc, fmt.Sprintf("brother budget reached (%d answers this run). You already have the user's bar: apply it yourself, let the tests be the done-check, and finish.", a.brotherBudget())), true
	}
	if a.delegatePending() {
		return toolFailure(tc, "not sent: brother is busy writing your delegate_file in the background (one brother tab). Write the independent files now; ask brother after the delegate result lands."+a.resultNote), true
	}
	if freshChat {
		return Msg{}, false
	}
	if a.asyncBrother(t.Name, tc.ID) {
		return toolReply(tc, a.startBrother(ctx, t, tc, input)+a.resultNote), true
	}
	if !fromMemory && !strings.HasPrefix(tc.ID, "ideal-") {
		if ans := a.brotherAnswer(ctx, true); ans != "" {
			return toolReply(tc, strings.TrimSpace(ans)+a.resultNote), true
		}
	}
	return Msg{}, false
}
