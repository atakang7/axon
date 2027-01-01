// Package state defines the live agent state model, append-only row shape,
// scrubber, and "state now" resolution shared by the daemon and readers.
package state

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// State is the exact lifecycle state of an Axon agent.
type State string

const (
	Starting State = "starting"
	Working  State = "working"
	NeedsYou State = "needs_you"
	Idle     State = "idle"
	Done     State = "done"
	Failed   State = "failed"
	Unknown  State = "unknown"
)

// AppDaemon marks the daemon's own heartbeat row in the state table.
const AppDaemon = "daemon"

// DaemonStaleAfter is how long a machine may go without a daemon heartbeat
// before a reader treats its active agents as unknown.
const DaemonStaleAfter = 30 * time.Second

// Valid reports whether s is one of the 7 defined agent states.
func Valid(s State) bool {
	switch s {
	case Starting, Working, NeedsYou, Idle, Done, Failed, Unknown:
		return true
	}
	return false
}

// IsActive reports whether an agent in state s is expected to still be alive
// and reporting; if its machine goes silent, active states become unknown.
func IsActive(s State) bool {
	switch s {
	case Starting, Working, NeedsYou, Idle:
		return true
	}
	return false
}

// Row is one append-only state transition for an agent (or a daemon heartbeat).
// Ordering per agent is strictly by Seq, never by wall clock alone.
type Row struct {
	AgentID       string    `json:"agent_id"`
	Machine       string    `json:"machine"`
	SessionID     string    `json:"session_id"`
	AgentName     string    `json:"agent_name"`
	App           string    `json:"app"`
	State         State     `json:"state"`
	Step          string    `json:"step"`
	StepStartedAt time.Time `json:"step_started_at"`
	QuestionID    string    `json:"question_id"`
	Question      string    `json:"question"`
	Reason        string    `json:"reason"`
	TraceID       string    `json:"trace_id"`
	At            time.Time `json:"at"`
	Seq           uint64    `json:"seq"`
	RecordedAt    time.Time `json:"recorded_at,omitempty"`
}

// DaemonAgentID returns the canonical agent_id for a machine's daemon heartbeat.
func DaemonAgentID(machine string) string {
	return machine + ":daemon"
}

const maxFieldLen = 240

// Scrub removes secrets and collapses newlines from Reason and Question so no
// secret, prompt dump, or multi-line tool output enters state rows.
func Scrub(r Row, redact func(string) string) Row {
	r.Reason = cleanLine(r.Reason, redact)
	r.Question = cleanLine(r.Question, redact)
	r.Step = cleanLine(r.Step, redact)
	return r
}

func cleanLine(s string, redact func(string) string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if redact != nil {
		s = redact(s)
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxFieldLen {
		s = strings.ToValidUTF8(s[:maxFieldLen], "") + "…"
	}
	return s
}

// ResolveNow reduces a set of rows (either full history or per-agent latest
// rows from ClickHouse) into the current state of every non-daemon agent.
//
// Rules:
//   - For each agent_id, the row with the highest Seq wins (never clock alone).
//   - Duplicate (agent_id, seq) rows are idempotent.
//   - If a machine's daemon heartbeat is stale or stopped, every active agent
//     on that machine is reported as unknown (never guessed as working).
func ResolveNow(rows []Row, now time.Time, staleAfter time.Duration) []Row {
	if staleAfter <= 0 {
		staleAfter = DaemonStaleAfter
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	latest := make(map[string]Row, len(rows))
	for _, r := range rows {
		if r.AgentID == "" {
			continue
		}
		cur, exists := latest[r.AgentID]
		if !exists || r.Seq > cur.Seq {
			latest[r.AgentID] = r
		}
	}

	// Build machine liveness map from daemon heartbeat rows.
	machineAlive := make(map[string]bool)
	machineHasHB := make(map[string]bool)
	for _, r := range latest {
		if r.App != AppDaemon || r.Machine == "" {
			continue
		}
		machineHasHB[r.Machine] = true
		if !IsActive(r.State) {
			machineAlive[r.Machine] = false
			continue
		}
		ref := r.At
		if !r.RecordedAt.IsZero() {
			ref = r.RecordedAt
		}
		machineAlive[r.Machine] = !ref.IsZero() && now.Sub(ref) <= staleAfter
	}

	out := make([]Row, 0, len(latest))
	for _, r := range latest {
		if r.App == AppDaemon {
			continue
		}
		if IsActive(r.State) {
			silent := false
			if machineHasHB[r.Machine] {
				silent = !machineAlive[r.Machine]
			} else {
				ref := r.At
				if !r.RecordedAt.IsZero() {
					ref = r.RecordedAt
				}
				if !ref.IsZero() && now.Sub(ref) > staleAfter {
					silent = true
				}
			}
			if silent {
				r.State = Unknown
				r.Step = ""
				r.StepStartedAt = time.Time{}
				r.QuestionID = ""
				r.Question = ""
				if r.Reason == "" {
					r.Reason = "machine stopped reporting"
				}
			}
		}
		out = append(out, r)
	}

	slices.SortFunc(out, func(a, b Row) int {
		return cmp.Or(
			cmp.Compare(a.Machine, b.Machine),
			cmp.Compare(a.AgentID, b.AgentID),
		)
	})
	return out
}
