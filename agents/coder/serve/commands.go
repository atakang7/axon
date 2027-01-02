package serve

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/atakang7/axon/acp"
	"github.com/atakang7/axon/agents/coder/config"
	"github.com/atakang7/axon/agents/coder/host"
	axon "github.com/atakang7/axon/runtime"
)

// commands are the things of Axon's own a window may ask between turns, as
// "_axon/<name>". They run while the session is idle.
var commands = map[string]func(*controls, order) error{
	"get_state":  func(*controls, order) error { return nil },
	"context":    (*controls).sendContext,
	"reset":      (*controls).reset,
	"change_cwd": (*controls).changeCwd,
	"undo":       (*controls).undo,

	"models":          (*controls).sendModels,
	"endpoints":       (*controls).sendEndpoints,
	"select_model":    (*controls).selectModel,
	"select_route":    (*controls).selectRoute,
	"select_pruner":   (*controls).selectPruner,
	"select_explorer": (*controls).selectExplorer,

	"favorite":             (*controls).setFavorite,
	"set_browser":          (*controls).setBrowser,
	"set_mentor":           (*controls).setMentor,
	"set_prune_mode":       (*controls).setPruneMode,
	"set_context_limit":    (*controls).setContextLimit,
	"set_reasoning_effort": (*controls).setReasoningEffort,
	"set_model_opts":       (*controls).setModelOpts,
}

// command runs one of them and returns what it has to show.
func (b *controls) command(r order) (any, error) {
	// Another process (the CLI, a hand edit) may have changed models.json since
	// this agent started; every setter saves the whole file, so start from disk.
	b.prefs = host.LoadModelPrefs()
	run, ok := commands[r.Type]
	if !ok {
		return nil, acp.NoMethod("_axon/" + r.Type)
	}
	b.reply = nil
	err := run(b, r)
	return b.reply, err
}

// sendContext replies with the next request as the model will see it, block by
// block. Commands only run between turns, so the session is not being written.
func (b *controls) sendContext(order) error {
	b.reply = b.agent.ContextSnapshot()
	return nil
}

func (b *controls) reset(order) error {
	b.agent.Reset()
	return b.agent.Session().Save()
}

func (b *controls) changeCwd(r order) error {
	_, err := b.agent.Cd(r.Path)
	return err
}

func (b *controls) undo(order) error {
	path, ok := b.agent.Undo()
	if !ok {
		return errors.New("No edit could be restored")
	}
	b.reply = map[string]any{"path": path}
	return nil
}

func (b *controls) sendModels(r order) error {
	from := ""
	for _, name := range slices.Sorted(maps.Keys(b.settings.Providers)) {
		if host.IsOpenRouterEndpoint(b.settings, name) {
			from = name
			break
		}
	}
	models, err := host.LoadCatalog(context.Background())
	if err != nil {
		return err
	}
	b.reply = map[string]any{
		"provider":  from,
		"models":    host.SearchCatalog(models, r.Query, b.prefs.Favorites, 1000, r.Filter == "free"),
		"favorites": favoriteModels(models, b.prefs.Favorites),
		"free":      host.FreeModels(models),
	}
	return nil
}

func (b *controls) sendEndpoints(r order) error {
	model := r.Model
	if model == "" {
		model = b.cfg.ModelName
	}
	eps, err := host.FetchEndpoints(context.Background(), model)
	if err != nil {
		return err
	}
	u := host.ProfileOf(b.agent.Session())
	// Ranking fills each endpoint's cost and eligibility for display only.
	// It never picks one: the provider is the user's remembered choice.
	host.RankEndpoints(eps, u)
	b.reply = map[string]any{
		"model": model, "endpoints": eps, "route": b.route,
		"profile": map[string]float64{"input": u.Input, "output": u.Output, "hit_rate": u.HitRate},
	}
	return nil
}

// selectModel switches models, restoring the provider remembered for the new one.
func (b *controls) selectModel(r order) error {
	return b.switchMain(r.Provider, r.Model, func() {
		b.prefs.Provider = r.Provider
		b.prefs.UseRouteFor(r.Model)
	})
}

func (b *controls) selectRoute(r order) error {
	return b.switchMain(b.cfg.Provider, b.cfg.ModelName, func() {
		b.prefs.Provider = b.cfg.Provider
		b.prefs.SetRoute(b.cfg.ModelName, r.Route)
	})
}

func (b *controls) setReasoningEffort(r order) error {
	switch r.ReasoningEffort {
	case "", "none", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		return fmt.Errorf("Invalid reasoning effort %q", r.ReasoningEffort)
	}
	return b.changeOpts(host.ModelOpts{ReasoningEffort: &r.ReasoningEffort})
}

func (b *controls) setModelOpts(r order) error {
	if len(r.Options) > 0 {
		plug := b.settings.ModelPlug(b.cfg.Provider)
		if plug == nil {
			return fmt.Errorf("provider %q has no model plug options", b.cfg.Provider)
		}
		for k, v := range r.Options {
			if err := plug.ValidateOption(k, v); err != nil {
				return err
			}
		}
	}
	opts := host.ModelOpts{
		Temperature: r.Temperature,
		ClearTemp:   r.ClearTemp,
		Options:     r.Options,
	}
	if r.ReasoningEffort != "" {
		effort := r.ReasoningEffort
		opts.ReasoningEffort = &effort
	}
	return b.changeOpts(opts)
}

func (b *controls) changeOpts(opts host.ModelOpts) error {
	return b.switchMain(b.cfg.Provider, b.cfg.ModelName, func() {
		b.prefs.ApplyOpts(&b.settings.Model, opts)
	})
}

// switchMain makes change, then rebuilds the main model as provider/model. If
// that fails the change is undone; otherwise it is saved.
func (b *controls) switchMain(provider, model string, change func()) error {
	prefs, settings := b.prefs, b.settings.Model
	prefs.Routes = maps.Clone(b.prefs.Routes)
	prefs.Options = maps.Clone(b.prefs.Options)
	settings.Options = maps.Clone(b.settings.Model.Options)
	change()
	if err := b.useModel(provider, model); err != nil {
		b.prefs, b.settings.Model = prefs, settings
		return err
	}
	return host.SaveModelPrefs(b.prefs)
}

// selectPruner picks who decides checkpoints. An empty model hands them back
// to the main model.
func (b *controls) selectPruner(r order) error {
	model, err := b.sideModel("pruner", r.Provider, r.Model)
	if err != nil {
		return err
	}
	if err := config.SavePruner(r.Provider, r.Model); err != nil {
		return err
	}
	b.agent.SetPrunerModel(model)
	b.cfg.Pruner = config.PrunerRef{Provider: r.Provider, Model: r.Model}
	return nil
}

// selectExplorer puts the chosen model at the head of the pool; the configured
// pool follows it. An empty model turns the explore tool off.
func (b *controls) selectExplorer(r order) error {
	ref := config.ExplorerRef{Provider: r.Provider, Model: r.Model}
	var pool []axon.Model
	if r.Model != "" {
		for _, id := range b.cfg.Explorer.Models {
			if id != r.Model {
				ref.Models = append(ref.Models, id)
			}
		}
		for _, id := range append([]string{r.Model}, ref.Models...) {
			m, err := b.sideModel("explorer", r.Provider, id)
			if err != nil {
				return err
			}
			pool = append(pool, m)
		}
	}
	if err := config.SaveExplorer(r.Provider, r.Model); err != nil {
		return err
	}
	b.agent.SetExplorerModels(pool...)
	b.cfg.Explorer = ref
	return nil
}

func (b *controls) setFavorite(r order) error {
	b.prefs.SetFavorite(r.Model, r.On)
	return host.SaveModelPrefs(b.prefs)
}

func (b *controls) setBrowser(r order) error {
	b.prefs.Browser = &r.On
	return host.SaveModelPrefs(b.prefs)
}

func (b *controls) setMentor(r order) error {
	b.prefs.SetMentor(r.On, r.Provider, r.Maximizer)
	return host.SaveModelPrefs(b.prefs)
}

func (b *controls) setPruneMode(r order) error {
	mode := axon.PruneMode(r.Mode)
	if !mode.Valid() {
		return errors.New("Invalid prune mode")
	}
	b.agent.SetPruneMode(mode)
	b.settings.Pruner.Mode = mode
	return nil
}

// setContextLimit takes effect on the next request, which is when the governor
// reads it. Zero is a real choice — no ceiling — and is saved as 0, not removed.
func (b *controls) setContextLimit(r order) error {
	if r.Tokens < 0 {
		return errors.New("Context limit must be 0 (no limit) or a token count")
	}
	if err := config.SaveContextLimit(r.Tokens); err != nil {
		return err
	}
	b.agent.SetContextLimit(r.Tokens)
	b.settings.Model.ContextLimit = &r.Tokens
	return nil
}

// sideModel builds the client for a pruner or explorer choice; an empty model
// is a nil client, the role's default. A model without a provider takes the
// main model's.
func (b *controls) sideModel(role string, provider, model string) (axon.Model, error) {
	if model == "" {
		return nil, nil
	}
	client, err := b.settings.NewClient(host.OrProvider(provider, b.cfg.Provider), model)
	if err != nil {
		return nil, err
	}
	return client, nil
}

// newMainClient builds the main model client; a variable so tests
// can make a switch fail.
var newMainClient = func(s axon.Settings, provider, model string) (axon.Model, error) {
	return s.NewModel(provider, model, true)
}

// useModel switches the agent to provider/model, routed to the provider the
// user chose for that model. Nothing is chosen for them.
func (b *controls) useModel(provider, model string) error {
	route := host.ResolveRoute(b.settings, provider, model, b.prefs)
	settings := b.settings.WithPickedRoute(provider, model, route)
	client, err := newMainClient(settings, provider, model)
	if err != nil {
		return err
	}
	b.agent.SetModel(client)
	b.settings, b.route = settings, route
	b.cfg.Provider, b.cfg.ModelName = provider, model
	return nil
}
