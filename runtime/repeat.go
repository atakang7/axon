package axon

import (
	"crypto/sha256"
	"fmt"
	"sync"
)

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
