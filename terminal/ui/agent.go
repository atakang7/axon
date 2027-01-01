package ui

import (
	"context"

	axon "github.com/atakang7/axon/v2/runtime"
)

// Agent is what the screen shows and steers. It runs in another process, so
// what it says about its session is a copy, and every order can fail.
type Agent interface {
	Session() *axon.Session
	SessionPath() string
	Goal() *axon.GoalView
	Context() (axon.ContextSnapshot, error)

	Step(ctx context.Context, input string) error
	Interrupt()

	Reset() error
	Undo() (path string, err error) // "" when there is nothing to undo
	Cd(path string) (cwd string, err error)
	Sessions() []axon.SessionMeta
	SwitchSession(path string) error

	SetModel(provider, model string) error
	SetPrunerModel(provider, model string) error   // no model: the main one decides
	SetExplorerModel(provider, model string) error // no model: no explorer
	SetPruneMode(mode axon.PruneMode) error
	SetContextLimit(tokens int) error
}
