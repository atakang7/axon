package axon

import "github.com/atakang7/axon/v2/internal/model"

// checkpointTrigger is the context size that forces a checkpoint now: an
// explicit trigger_tokens if the session set one, otherwise the usual share of
// model.context_limit. When no ceiling is configured at all (0, no budget) the
// share is taken of the historical default ceiling — the ceiling is a cap on a
// request, not a request to stop tidying, and the size that tidying aims at is
// the same 32K it has always been. The trigger cuts bloat, never a working set
// the model chose to keep.
func (a *Agent) checkpointTrigger() int {
	trigger := a.settings.Pruner.SafeTrigger(a.limit())
	if trigger == 0 && a.settings.Model.ContextLimit != nil && *a.settings.Model.ContextLimit == 0 {
		// No ceiling was asked for, so nothing follows from it: take the share
		// of the size a config that says nothing would have been held to.
		trigger = a.settings.Pruner.SafeTrigger(ResolveContextLimit(DefaultContextLimit))
	}
	return trigger
}

// viewTokens estimates the next request with the agent's current tools.
func (a *Agent) viewTokens() int {
	n, err := requestInputTokens(Request{Messages: a.session.ContextMessages(a.settings.Pruner.ContextWindow()), Tools: toolSpecs(a.tools)}, model.NameOf(a.model))
	if err != nil {
		return 0
	}
	return n
}
