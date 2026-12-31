package axon

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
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

// repeatLimit is how many identical calls in a row may return the same
// result before the next one is refused. Waiting for the same text with the
// same timeout, re-reading the same file, re-running a command that failed
// the same way: the third try learns nothing the first two did not, and small
// models loop on it for minutes.
const repeatLimit = 2

// repeatGuard counts, per call (tool name plus arguments), how many times in
// a row the call returned the same output. A different output, or a new user
// message, starts the count again, so a test re-run after an edit is never
// blocked. Safe for concurrent tool calls.
type repeatGuard struct {
	mu    sync.Mutex
	calls map[string]repeatState
}

type repeatState struct {
	out    [32]byte
	streak int
}

func callKey(name, args string) string { return name + "\x00" + args }

// blocked reports whether this call has already returned the same result
// repeatLimit times in a row, and if so the message the model sees instead.
func (g *repeatGuard) blocked(name, args string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if st, ok := g.calls[callKey(name, args)]; ok && st.streak >= repeatLimit {
		return fmt.Sprintf("not run: this exact %s call already returned the same result %d times in a row. Repeating it will not change anything. Change approach: check the state another way, use different arguments, or report what blocks you.", name, st.streak)
	}
	return ""
}

// record notes the output of a call that ran.
func (g *repeatGuard) record(name, args, out string) {
	sum := sha256.Sum256([]byte(out))
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.calls == nil {
		g.calls = map[string]repeatState{}
	}
	k := callKey(name, args)
	st := g.calls[k]
	if st.streak > 0 && st.out == sum {
		st.streak++
	} else {
		st = repeatState{out: sum, streak: 1}
	}
	g.calls[k] = st
}

// reset forgets every call: a new user message may ask for the same call again.
func (g *repeatGuard) reset() {
	g.mu.Lock()
	g.calls = nil
	g.mu.Unlock()
}

// A model that does not trust its context reads the same text again: a traced
// run on 2026-10-24 read one file eight times in a turn. Each copy is paid on
// every later request. A read whose result is exactly a block the next
// request already shows in full returns a pointer to it instead.

// minDedupBytes is the smallest result worth replacing with a pointer.
const minDedupBytes = 400

// dedupRead replaces a read result that repeats a block still in full view.
func (a *Agent) dedupRead(m Msg) Msg {
	if m.Role != "tool" || m.ToolName != toolRead || m.ToolFailed || len(m.Content) < minDedupBytes {
		return m
	}
	for _, v := range a.session.contextView(a.settings.Pruner.ContextWindow()) {
		if v.Role != "tool" || v.ToolName != toolRead || v.ID == "" {
			continue
		}
		if stripBlockID(v.Content) == m.Content {
			m.Content = fmt.Sprintf("[unchanged: the same text is block #%s, still in your context in full. Use it from there; nothing was added.]", v.ID)
			return m
		}
	}
	return m
}

// stripBlockID removes the "[#m12]\n" prefix the loop puts on results.
func stripBlockID(content string) string {
	if strings.HasPrefix(content, "[#") {
		if i := strings.Index(content, "]\n"); i > 0 && i < 16 {
			return content[i+2:]
		}
	}
	return content
}
