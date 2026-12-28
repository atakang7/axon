package session

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/atakang7/axon/v2/internal/model"
)

// A talk is sent whole with every request, and a service refuses all of it
// when one call in it is malformed: no result, no id of its own, arguments
// that are not a JSON object. One such call would end the talk for good, so
// none is ever kept: they are mended as they come in, and in a talk an older
// Axon left behind, as it is opened.

const noResult = "no result: the work was stopped before this call finished, so it may be done in part or not at all"

const unreadable = "unreadable_arguments"

var notInAName = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// Unreadable returns what the model sent as arguments when it was not a JSON
// object. Such a call can't be run, only told back.
func Unreadable(args string) (string, bool) {
	var kept map[string]string
	if json.Unmarshal([]byte(args), &kept) != nil || len(kept) != 1 {
		return "", false
	}
	raw, ok := kept[unreadable]
	return raw, ok
}

// tidyCalls mends calls in place, so whoever runs them sees the same ids.
func tidyCalls(calls []model.ToolCall, taken map[string]bool) {
	for i := range calls {
		c := &calls[i]
		for n := len(taken); c.ID == "" || taken[c.ID]; n++ {
			c.ID = fmt.Sprintf("call%05d", n) // nine letters and digits: the strictest service's rule
		}
		taken[c.ID] = true
		if c.Function.Name = notInAName.ReplaceAllString(c.Function.Name, "_"); c.Function.Name == "" {
			c.Function.Name = "unnamed"
		}
		var args map[string]json.RawMessage
		switch err := json.Unmarshal([]byte(c.Function.Arguments), &args); {
		case c.Function.Arguments == "" || err == nil && args == nil: // nothing, or null
			c.Function.Arguments = "{}"
		case err != nil:
			raw, _ := json.Marshal(map[string]string{unreadable: c.Function.Arguments})
			c.Function.Arguments = string(raw)
		}
	}
}

func callIDs(ms []model.Msg) map[string]bool {
	ids := map[string]bool{}
	for _, m := range ms {
		for _, c := range m.ToolCalls {
			ids[c.ID] = true
		}
	}
	return ids
}

// openCalls are the calls of the last reply that have no result yet.
func openCalls(ms []model.Msg) []model.ToolCall {
	answered := map[string]bool{}
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].Role == "tool" {
			answered[ms[i].ToolCallID] = true
			continue
		}
		var open []model.ToolCall
		for _, c := range ms[i].ToolCalls {
			if !answered[c.ID] {
				open = append(open, c)
			}
		}
		return open
	}
	return nil
}

func unanswered(c model.ToolCall) model.Msg {
	return model.Msg{Role: "tool", ToolCallID: c.ID, ToolName: c.Function.Name, Content: noResult, ToolFailed: true}
}

// mendCalls makes a talk read from disk one a service accepts. Calls at its
// very end stay open: another window may be working on them this moment, and
// Append closes them when the talk goes on here.
func mendCalls(ms []model.Msg) []model.Msg {
	out := make([]model.Msg, 0, len(ms))
	taken := map[string]bool{}
	names := map[string][]string{} // the id a result was given → the mended ids waiting for it
	for _, m := range ms {
		if m.Role == "tool" {
			waiting := names[m.ToolCallID]
			if len(waiting) == 0 {
				continue // its call is gone; a result alone says nothing
			}
			names[m.ToolCallID] = waiting[1:]
			m.ToolCallID = waiting[0]
			out = append(out, m)
			continue
		}
		for _, c := range openCalls(out) {
			out = append(out, unanswered(c))
		}
		clear(names)
		if len(m.ToolCalls) > 0 {
			was := make([]string, len(m.ToolCalls))
			for i, c := range m.ToolCalls {
				was[i] = c.ID
			}
			tidyCalls(m.ToolCalls, taken)
			for i, c := range m.ToolCalls {
				names[was[i]] = append(names[was[i]], c.ID)
			}
		}
		out = append(out, m)
	}
	return out
}
