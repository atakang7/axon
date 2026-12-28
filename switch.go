package axon

import (
	"errors"

	"github.com/atakang7/axon/v2/internal/session"
)

// SwitchSession replaces the agent's current session with the one stored at
// path, rebinding the built-in tools to the new session and rebuilding the
// system prompt from the agent's role text. Background shells are killed, since
// they belong to the session being left.
//
// A path that does not exist or cannot be parsed starts a fresh session at that
// path instead, so a switch to a not-yet-existing file is treated as "begin a
// new session there" rather than an error. One that is there but cannot be
// read now is an error: the agent stays in its session, and trying again helps.
func (a *Agent) SwitchSession(path string) error {
	if path == "" {
		return errors.New("agent: SwitchSession requires a path")
	}

	// A talk that can't be saved now is only here: keep it until it can be.
	if a.unsaved.Load() && a.session.Save() != nil {
		if a.owed == nil {
			a.owed = map[string]*Session{}
		}
		a.owed[a.session.Path()] = a.session
	}
	sess, held := a.owed[path]
	if !held {
		var err error
		if sess, err = session.Open(path); err != nil {
			return err
		}
	}
	delete(a.owed, path)
	a.unsaved.Store(held)

	a.endCommands()
	a.titleCh = nil // that name is for the talk being left

	a.session = sess
	a.initSessionMessages()

	a.rebindTools()

	return nil
}
