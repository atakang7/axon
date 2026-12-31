package axon

import (
	"strings"
	"sync"
)

const (
	reasoningLoopWindow     = 120
	reasoningLoopMinChars   = 1536
	reasoningLoopCheckStep  = 512
	reasoningLoopMinRepeats = 3
)

// reasoningGuardNote replaces a looped reasoning attempt on retry. It is
// ephemeral (never saved in session history).
const reasoningGuardNote = "[runtime note: your last reasoning entered a repetition loop without acting. Stop repeating, reason briefly, and emit the next concrete tool call or answer.]"

// reasoningGuard watches a single model attempt's streaming reasoning and
// raises a red flag only when the model enters a genuine repetition loop
// without emitting any text or tool call.
type reasoningGuard struct {
	mu        sync.Mutex
	buf       strings.Builder
	nextCheck int
	acted     bool
	tripped   string
	onTrip    func(reason string)
}

func newReasoningGuard(onTrip func(reason string)) *reasoningGuard {
	return &reasoningGuard{
		nextCheck: reasoningLoopMinChars,
		onTrip:    onTrip,
	}
}

// MarkActed disarms the guard once the model begins outputting text or tool
// arguments.
func (g *reasoningGuard) MarkActed() {
	g.mu.Lock()
	g.acted = true
	g.mu.Unlock()
}

// Add inspects a streamed reasoning chunk. Once tripped, further chunks are
// ignored.
func (g *reasoningGuard) Add(chunk string) {
	if chunk == "" {
		return
	}
	var trip string
	g.mu.Lock()
	if g.acted || g.tripped != "" {
		g.mu.Unlock()
		return
	}
	g.buf.WriteString(chunk)
	n := g.buf.Len()
	if n >= g.nextCheck {
		g.nextCheck = n + reasoningLoopCheckStep
		if hasReasoningLoop(g.buf.String()) {
			trip = "reasoning entered a repetition loop without acting"
		}
	}
	if trip != "" {
		g.tripped = trip
	}
	cb := g.onTrip
	g.mu.Unlock()
	if trip != "" && cb != nil {
		cb(trip)
	}
}

// Reason returns why the guard tripped, or "" if the attempt was clean.
func (g *reasoningGuard) Reason() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tripped
}

// hasReasoningLoop checks whether the trailing window of reasoning text has
// already repeated multiple times earlier in the same turn.
func hasReasoningLoop(s string) bool {
	trimmed := strings.TrimRight(s, " \t\r\n")
	if len(trimmed) < reasoningLoopWindow*(reasoningLoopMinRepeats+1) {
		return false
	}
	needle := trimmed[len(trimmed)-reasoningLoopWindow:]
	if len(strings.TrimSpace(needle)) < reasoningLoopWindow/2 {
		return false
	}
	prior := trimmed[:len(trimmed)-reasoningLoopWindow]
	return strings.Count(prior, needle) >= reasoningLoopMinRepeats
}

// watch returns s with every delta also seen by the guard.
func (g *reasoningGuard) watch(s Stream) Stream {
	reasoning, token, toolArgs := s.Reasoning, s.Token, s.ToolArgs
	s.Reasoning = func(t string) {
		g.Add(t)
		if reasoning != nil {
			reasoning(t)
		}
	}
	s.Token = func(t string) {
		g.MarkActed()
		if token != nil {
			token(t)
		}
	}
	s.ToolArgs = func(name, delta string) {
		g.MarkActed()
		if toolArgs != nil {
			toolArgs(name, delta)
		}
	}
	return s
}
