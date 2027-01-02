package serve

import (
	"github.com/atakang7/axon/agents/coder/browser"
	"github.com/atakang7/axon/agents/coder/config"
	"github.com/atakang7/axon/agents/coder/host"
	axon "github.com/atakang7/axon/runtime"
)

// controls are what a window of ours can turn on an agent: its model, its
// limits, its folder.
type controls struct {
	agent    *axon.Agent
	cfg      config.Config
	settings axon.Settings
	// prefs are the user's model choices; route is the provider tag the
	// current model is routed to ("" lets OpenRouter route).
	prefs host.ModelPrefs
	route string
	// reply is what a command has to show.
	reply any
}

// order is a command and whatever it needs.
type order struct {
	Type     string `json:"-"`
	Text     string `json:"text"`
	Path     string `json:"path"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Mode     string `json:"mode"`
	// Tokens is the context limit a set_context_limit asks for: 0 means no
	// ceiling, a positive count is the ceiling.
	Tokens          int            `json:"tokens"`
	Query           string         `json:"query"`
	On              bool           `json:"on"`
	Route           string         `json:"route"`
	Filter          string         `json:"filter"`
	ReasoningEffort string         `json:"reasoning_effort"`
	Maximizer       *bool          `json:"maximizer,omitempty"`
	Temperature     *float64       `json:"temperature,omitempty"`
	ClearTemp       bool           `json:"clear_temperature,omitempty"`
	Options         map[string]any `json:"options,omitempty"`
}

// state is everything a window of ours shows about the agent. Only while the
// session is idle.
func (b *controls) state() map[string]any {
	s := b.agent.Session()
	session := map[string]any{"id": s.ID, "path": s.Path(), "cwd": s.Cwd, "title": s.Title, "turn": s.Turn, "messages": len(s.Messages), "edits": s.Edits, "task": s.CurrentTask}
	providers := map[string][]string{}
	for name, p := range b.settings.Providers {
		for model := range p.Models {
			providers[name] = append(providers[name], model)
		}
	}
	// An empty pruner_model means the main model decides checkpoints; an
	// empty explorer_model means no explore tool.
	return map[string]any{"name": b.cfg.Name, "theme": b.prefs.Theme, "provider": b.cfg.Provider, "model": b.cfg.ModelName, "pruner_provider": b.cfg.Pruner.Provider, "pruner_model": b.cfg.Pruner.Model, "explorer_provider": b.cfg.Explorer.Provider, "explorer_model": b.cfg.Explorer.Model, "explorer_models": b.cfg.Explorer.Models,
		"prune_mode": b.settings.Pruner.Mode, "checkpoint_tokens": b.settings.Pruner.Trigger(b.settings.Model.Limit()), "checkpoints": len(s.Checkpoints),
		"trace":         b.agent.Traces(),
		"context_limit": b.settings.Model.Limit().Resolved(),
		"providers":     providers, "session": session, "busy": false, "background": b.agent.BackgroundRunning(), "usage": map[string]any{"prompt": s.PromptTokens, "completion": s.CompletionTokens, "cost": s.Cost, "cached": s.CachedTokens, "requests": s.Requests, "explorer": s.ExplorerTokens}, "goal": s.ActiveGoalView(), "todos": append([]axon.Todo{}, s.Todos...),
		"favorites": b.prefs.Favorites, "route": b.route, "route_chosen": b.prefs.RouteFor(b.cfg.ModelName) != "", "openrouter": host.IsOpenRouterEndpoint(b.settings, b.cfg.Provider),
		"reasoning_effort":  b.settings.Model.ReasoningEffort,
		"temperature":       b.settings.Model.Temperature,
		"model_controls":    b.settings.ModelControls(b.cfg.Provider),
		"model_options":     host.EffectiveModelOptions(b.settings.Model),
		"vision":            host.ModelSupportsVision(b.settings, b.cfg.Provider, b.cfg.ModelName),
		"browser":           browser.HasConfiguredBrowserMCP(b.cfg.MCPServers) || browser.Enabled(b.prefs.Browser),
		"browser_available": browser.HasConfiguredBrowserMCP(b.cfg.MCPServers) || browser.PickServer() != nil,
		"mentor":            host.MentorEnabled(b.prefs),
		"mentor_site":       host.OrProvider(b.prefs.MentorSite, "chatgpt"),
		"maximizer":         b.prefs.Maximizer,
		"mentor_available":  browser.DiscoverMentorServer("") != nil}
}

// favoriteModels returns the catalog entries of the favourites, in their order.
func favoriteModels(models []host.CatalogModel, favorites []string) []host.CatalogModel {
	byID := map[string]host.CatalogModel{}
	for _, m := range models {
		byID[m.ID] = m
	}
	var out []host.CatalogModel
	for _, id := range favorites {
		if m, ok := byID[id]; ok {
			out = append(out, m)
		} else {
			out = append(out, host.CatalogModel{ID: id, Name: id})
		}
	}
	return out
}
