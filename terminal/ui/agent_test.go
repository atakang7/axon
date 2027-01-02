package ui

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/atakang7/axon/v2/acp/view"
)

// fakeAgent does what it is told and remembers it. A provider called missing
// fails.
type fakeAgent struct {
	state    view.State
	sessions []view.SessionMeta
	edited   string // the file Undo puts back
	stepped  []string
}

func newFake() *fakeAgent {
	return &fakeAgent{state: view.State{
		Name: "axon", Model: "test-model", Provider: "local", OpenRouter: true, ModelOptions: map[string]any{},
		Providers: map[string][]string{"local": {"m2", "m1"}},
		Session:   view.Session{ID: "s1", Path: "/s/s1.json", Cwd: "/work/shop"},
	}}
}

func (a *fakeAgent) State() view.State { return a.state }

func (a *fakeAgent) Context() (view.ContextSnapshot, error) {
	return view.ContextSnapshot{Blocks: []view.ContextBlock{{ID: "m1", Role: "user", State: "full", Text: "hi", Tokens: 1}}, Tokens: 1}, nil
}

func (a *fakeAgent) Step(_ context.Context, input string) error {
	a.stepped = append(a.stepped, input)
	return nil
}
func (a *fakeAgent) Interrupt()   {}
func (a *fakeAgent) Reset() error { a.state.Session.Turn = 0; return nil }

func (a *fakeAgent) Undo() (string, error) {
	path := a.edited
	a.edited = ""
	return path, nil
}

func (a *fakeAgent) Cd(path string) (string, error) {
	if path == "missing" {
		return "", errors.New("no such folder")
	}
	a.state.Session.Cwd = path
	return path, nil
}

func (a *fakeAgent) Sessions() []view.SessionMeta { return a.sessions }

func (a *fakeAgent) SwitchSession(path string) error {
	for _, m := range a.sessions {
		if m.Path == path {
			a.state.Session = view.Session{ID: m.ID, Path: m.Path, Cwd: m.Cwd, Turn: m.Turn}
			a.state.Usage = view.Usage{Prompt: 7, Completion: 3, Cost: 0.5}
			return nil
		}
	}
	return errors.New("that session is no longer there")
}

func (a *fakeAgent) Models(string, bool) ([]CatalogItem, error) { return nil, nil }

func (a *fakeAgent) Endpoints(string) ([]RouteOption, error) {
	return []RouteOption{{Tag: "anthropic", ProviderName: "Anthropic", Context: 200000}}, nil
}

func pick(provider, model string, to *string) error {
	if provider == "missing" {
		return errors.New("no such provider")
	}
	*to = model
	return nil
}

func (a *fakeAgent) SetModel(provider, model string) error {
	return pick(provider, model, &a.state.Model)
}
func (a *fakeAgent) SetPrunerModel(provider, model string) error {
	return pick(provider, model, &a.state.PrunerModel)
}
func (a *fakeAgent) SetExplorerModel(provider, model string) error {
	return pick(provider, model, &a.state.ExplorerModel)
}
func (a *fakeAgent) SetRoute(route string) error { a.state.Route = route; return nil }

func (a *fakeAgent) SetModelOpts(o view.ModelOpts) error {
	if o.ReasoningEffort != nil {
		a.state.ReasoningEffort = *o.ReasoningEffort
	}
	if o.ClearTemp || o.Temperature != nil {
		a.state.Temperature = o.Temperature
	}
	for k, v := range o.Options {
		a.state.ModelOptions[k] = v
	}
	return nil
}

func (a *fakeAgent) SetPruneMode(mode view.PruneMode) error { a.state.PruneMode = mode; return nil }
func (a *fakeAgent) SetContextLimit(tokens int) error       { a.state.ContextLimit = tokens; return nil }

func (a *fakeAgent) SetFavorite(model string, on bool) error {
	a.state.Favorites = slices.DeleteFunc(slices.Clone(a.state.Favorites), func(f string) bool { return f == model })
	if on {
		a.state.Favorites = append(a.state.Favorites, model)
	}
	return nil
}

func (a *fakeAgent) SetMentor(on bool, site string, maximizer *bool) error {
	a.state.Mentor, a.state.MentorSite = on, site
	if maximizer != nil {
		a.state.Maximizer = *maximizer
	}
	return nil
}

func (a *fakeAgent) SetBrowser(on bool) error { a.state.Browser = on; return nil }

func modelOf(a *fakeAgent) Model { return New(Options{Agent: a, Context: context.Background()}) }

func newTestModel(t *testing.T) Model {
	t.Helper()
	return modelOf(newFake())
}
