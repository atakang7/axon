package axon

import (
	"fmt"
	"strings"
	"sync"
)

// maxTurnReasoningChars caps how much uninterrupted reasoning a single turn
// may stream before emitting any text or tool call. At ~3-4 chars/token,
// 24,000 chars is ~6K-7K reasoning tokens in one turn — enough for genuine
// algorithm design without burning credits on runaway monologues.
const maxTurnReasoningChars = 24000

// maxFinalTurnReasoningChars is the hard ceiling on the final fallback retry
// so a legitimately hard turn gets extra room without ever hanging a 15-30m
// task in an unbounded monologue.
const maxFinalTurnReasoningChars = 64000

const (
	reasoningLoopWindow    = 120
	reasoningLoopMinChars  = 1536
	reasoningLoopCheckStep = 512
	reasoningLoopMinRepeats = 3
)

// reasoningGuardNote replaces the stalled reasoning attempt on retry. It is
// ephemeral (never saved in session history).
const reasoningGuardNote = "[runtime note: your last reasoning stalled in a loop or ran too long without acting. Reason briefly now and take the next concrete tool call or answer—do not re-derive or draft full files in thought.]"

// reasoningGuardFinalNote is used after repeated reasoning trips on the same
// turn to force immediate incremental action instead of full-file planning.
const reasoningGuardFinalNote = "[runtime note: STOP planning in thought. Emit ONE small concrete tool call right now (e.g., write a partial file/skeleton or run a quick check) and iterate.]"

// reasoningGuard watches a single model attempt's streaming reasoning and
// raises a red flag when the model loops in thought or reasons excessively
// without emitting any text or tool call.
type reasoningGuard struct {
	mu          sync.Mutex
	maxChars    int
	buf         strings.Builder
	nextCheck   int
	acted       bool
	tripped     string
	onTrip      func(reason string)
}

func newReasoningGuard(maxChars int, onTrip func(reason string)) *reasoningGuard {
	if maxChars == 0 {
		maxChars = maxTurnReasoningChars
	}
	return &reasoningGuard{
		maxChars:  maxChars,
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
	if g.maxChars > 0 && n >= g.maxChars {
		trip = fmt.Sprintf("single-turn reasoning exceeded %d chars without acting", g.maxChars)
	} else if n >= g.nextCheck {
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
