package axon

import "github.com/atakang7/axon/v2/internal/session"

// The talk itself lives in internal/session; these are its names for whoever
// builds on the agent.
type (
	Session     = session.Session
	SessionMeta = session.Meta
	Todo        = session.Todo
	GoalView    = session.GoalView
)

// LoadOrCreateSessionAt opens the talk at p, or begins one there.
func LoadOrCreateSessionAt(p string) *Session { return session.OpenOrNew(p) }

// ListSessions lists the talks kept in dir, newest first.
func ListSessions(dir, currentPath string) []SessionMeta { return session.List(dir, currentPath) }
