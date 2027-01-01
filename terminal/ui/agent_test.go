package ui

import (
	"context"

	axon "github.com/atakang7/axon/v2/runtime"
)

// inHere is an agent in the test's own process.
type inHere struct{ *axon.Agent }

func (a inHere) Goal() *axon.GoalView                   { return a.Session().ActiveGoalView() }
func (a inHere) Context() (axon.ContextSnapshot, error) { return a.ContextSnapshot(), nil }
func (a inHere) Interrupt()                             { a.Agent.Interrupt() }
func (a inHere) Reset() error                           { a.Agent.Reset(); return nil }

func (a inHere) Step(ctx context.Context, input string) error {
	_, err := a.Agent.Step(ctx, input)
	return err
}

func (a inHere) Undo() (string, error) {
	path, _ := a.Agent.Undo()
	return path, nil
}

func (a inHere) SetPruneMode(mode axon.PruneMode) error { a.Agent.SetPruneMode(mode); return nil }
func (a inHere) SetContextLimit(tokens int) error       { a.Agent.SetContextLimit(tokens); return nil }

func (a inHere) SetModel(provider, model string) error {
	return a.use(a.Agent.SetModel, provider, model)
}

func (a inHere) SetPrunerModel(provider, model string) error {
	return a.use(a.Agent.SetPrunerModel, provider, model)
}

func (a inHere) SetExplorerModel(provider, model string) error {
	return a.use(a.Agent.SetExplorerModel, provider, model)
}

func (a inHere) use(set func(axon.Model), provider, model string) error {
	if model == "" {
		set(nil)
		return nil
	}
	client, err := testSettings().NewClient(provider, model)
	if err == nil {
		set(client)
	}
	return err
}
