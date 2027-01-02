package ui

import (
	"context"

	"github.com/atakang7/axon/v2/acp/view"
)

// Agent is what the screen shows and steers. It runs in another process, so
// what it says about itself is a copy, and every order can fail. Orders are for
// an idle agent; State has changed when one returns.
type Agent interface {
	State() view.State
	Context() (view.ContextSnapshot, error)

	Step(ctx context.Context, input string) error
	Interrupt()

	Reset() error
	Undo() (path string, err error) // "" when there is nothing to undo
	Cd(path string) (cwd string, err error)
	Sessions() []view.SessionMeta
	SwitchSession(path string) error

	Models(query string, freeOnly bool) ([]CatalogItem, error)
	Endpoints(model string) ([]RouteOption, error)
	SetModel(provider, model string) error
	SetRoute(route string) error // "" lets OpenRouter choose
	SetModelOpts(opts view.ModelOpts) error
	SetPrunerModel(provider, model string) error   // no model: the main one decides
	SetExplorerModel(provider, model string) error // no model: no explorer
	SetPruneMode(mode view.PruneMode) error
	SetContextLimit(tokens int) error
	SetFavorite(model string, on bool) error
	SetMentor(on bool, site string, maximizer *bool) error // nil keeps the saved one
	SetBrowser(on bool) error
}
