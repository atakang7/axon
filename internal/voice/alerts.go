package voice

import (
	"fmt"
	"strings"
	"sync"
)

// AlertQueue buffers proactive Agent -> Voice lifecycle events while the user
// is recording or listening, coalescing multiple normal updates into one crisp
// spoken summary and prioritizing urgent approval/failure alerts.
type AlertQueue struct {
	mu     sync.Mutex
	events []VoiceEvent
}

// Push adds a non-silent event to the queue.
func (q *AlertQueue) Push(ev VoiceEvent) {
	if ev.Priority == PrioritySilent || strings.TrimSpace(ev.Summary) == "" {
		return
	}
	q.mu.Lock()
	q.events = append(q.events, ev)
	q.mu.Unlock()
}

// Len returns the number of queued alerts.
func (q *AlertQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.events)
}

// DrainSpoken drains all queued alerts and returns a concise line to speak
// aloud plus the agent ID to focus (non-empty when an urgent decision is waiting).
func (q *AlertQueue) DrainSpoken() (spoken string, focusAgentID string) {
	q.mu.Lock()
	evs := q.events
	q.events = nil
	q.mu.Unlock()

	if len(evs) == 0 {
		return "", ""
	}
	// Highest priority event wins focus (urgent needs_decision first).
	best := evs[0]
	for _, ev := range evs[1:] {
		if ev.Priority > best.Priority {
			best = ev
		}
	}
	if best.Priority >= PriorityHigh {
		focusAgentID = best.AgentID
	}
	if len(evs) == 1 {
		name := evs[0].AgentName
		if name == "" {
			name = evs[0].AgentID
		}
		if name != "" {
			return fmt.Sprintf("%s: %s", name, evs[0].Summary), focusAgentID
		}
		return evs[0].Summary, focusAgentID
	}
	parts := make([]string, 0, len(evs))
	for _, ev := range evs {
		name := ev.AgentName
		if name == "" {
			name = ev.AgentID
		}
		if name != "" {
			parts = append(parts, fmt.Sprintf("%s %s", name, ev.Summary))
		} else {
			parts = append(parts, ev.Summary)
		}
	}
	return fmt.Sprintf("%d updates: %s", len(evs), strings.Join(parts, "; ")), focusAgentID
}
