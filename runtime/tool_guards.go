package axon

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// envFailCap is how many env_* calls may fail in a row before the next one is
// refused: an unreachable env does not come back by being asked again.
const envFailCap = 3

// placeholderContent matches the summary history shows in place of a written
// file's content; a model that copies it would write the summary to disk.
var placeholderContent = regexp.MustCompile(`^\s*\[\d+ characters( written|\])`)

// guardCall refuses a call that cannot do what the model wants, before it runs.
func (a *Agent) guardCall(tc ToolCall, input json.RawMessage) (Msg, bool) {
	fail := func(text string) (Msg, bool) {
		return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: text, ToolFailed: true}, true
	}
	var args map[string]any
	if json.Unmarshal(input, &args) == nil {
		for _, key := range []string{"content", "new_str", "new_string"} {
			if v, ok := args[key].(string); ok && placeholderContent.MatchString(v) {
				return fail("not written: " + key + " is the placeholder your history shows for an earlier write, not file content. Send the full content.")
			}
		}
	}
	if strings.HasPrefix(tc.Function.Name, "env_") && a.envFails.Load() >= envFailCap {
		a.envFails.Add(-1) // let one probe through next time
		return fail(fmt.Sprintf("not run: env calls failed %d times in a row. Stop retrying; work in the local workspace or tell the user the env is down.", envFailCap))
	}
	return Msg{}, false
}

func (a *Agent) noteEnvResult(name string, err error) {
	if !strings.HasPrefix(name, "env_") {
		return
	}
	if err != nil {
		a.envFails.Add(1)
	} else {
		a.envFails.Store(0)
	}
}
