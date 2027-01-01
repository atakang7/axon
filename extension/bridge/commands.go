package bridge

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/coder/host"
	axon "github.com/atakang7/axon/v2/runtime"
)

// editorCommands are the requests an editor may make between turns. They run
// with the bridge's mu held and the session idle; "step" and "cancel" are
// handled before them.
var editorCommands = map[string]func(*editorBridge, editorRequest) error{
	"get_state":      func(*editorBridge, editorRequest) error { return nil },
	"context":        (*editorBridge).sendContext,
	"history":        (*editorBridge).sendHistory,
	"reset":          (*editorBridge).reset,
	"switch_session": (*editorBridge).switchSession,
	"change_cwd":     (*editorBridge).changeCwd,
	"undo":           (*editorBridge).undo,

	"models":          (*editorBridge).sendModels,
	"endpoints":       (*editorBridge).sendEndpoints,
	"select_model":    (*editorBridge).selectModel,
	"select_route":    (*editorBridge).selectRoute,
	"select_pruner":   (*editorBridge).selectPruner,
	"select_explorer": (*editorBridge).selectExplorer,

	"favorite":             (*editorBridge).setFavorite,
	"set_browser":          (*editorBridge).setBrowser,
	"set_mentor":           (*editorBridge).setMentor,
	"set_prune_mode":       (*editorBridge).setPruneMode,
	"set_context_limit":    (*editorBridge).setContextLimit,
	"set_reasoning_effort": (*editorBridge).setReasoningEffort,
	"set_model_opts":       (*editorBridge).setModelOpts,
}

func (b *editorBridge) command(r editorRequest) error {
	// Another process (the CLI, a hand edit) may have changed models.json since
	// this bridge started; every setter saves the whole file, so start from disk.
	b.prefs = host.LoadModelPrefs()
	run, ok := editorCommands[r.Type]
	if !ok {
		return fmt.Errorf("Unknown editor command %q", r.Type)
	}
	return run(b, r)
}

// sendContext replies with the next request as the model will see it, block by
// block. Commands only run between turns, so the session is not being written.
func (b *editorBridge) sendContext(editorRequest) error {
	b.reply = b.agent.ContextSnapshot()
	return nil
}

// sendHistory replies with the current session's log as recorded, for an
// editor that did not watch it happen.
func (b *editorBridge) sendHistory(editorRequest) error {
	b.reply = historyOf(b.agent.Session())
	return nil
}

func (b *editorBridge) reset(editorRequest) error {
	b.agent.Reset()
	return b.agent.Session().Save()
}

func (b *editorBridge) switchSession(r editorRequest) error {
	if err := b.agent.SwitchSession(r.Path); err != nil {
		return err
	}
	return b.agent.Session().Save()
}

func (b *editorBridge) changeCwd(r editorRequest) error {
	_, err := b.agent.Cd(r.Path)
	return err
}

func (b *editorBridge) undo(editorRequest) error {
	if _, ok := b.agent.Undo(); !ok {
		return errors.New("No edit could be restored")
	}
	return nil
}

func (b *editorBridge) sendModels(r editorRequest) error {
	models, err := host.LoadCatalog(context.Background())
	if err != nil {
		return err
	}
	b.reply = map[string]any{
		"models":    host.SearchCatalog(models, r.Query, b.prefs.Favorites, 1000, r.Filter == "free"),
		"favorites": favoriteModels(models, b.prefs.Favorites),
		"free":      host.FreeModels(models),
	}
	return nil
}

func (b *editorBridge) sendEndpoints(r editorRequest) error {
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
func (b *editorBridge) selectModel(r editorRequest) error {
	return b.switchMain(r.Provider, r.Model, func() {
		b.prefs.Provider = r.Provider
		b.prefs.UseRouteFor(r.Model)
	})
}

func (b *editorBridge) selectRoute(r editorRequest) error {
	return b.switchMain(b.cfg.Provider, b.cfg.ModelName, func() {
		b.prefs.Provider = b.cfg.Provider
		b.prefs.SetRoute(b.cfg.ModelName, r.Route)
	})
}

func (b *editorBridge) setReasoningEffort(r editorRequest) error {
	switch r.ReasoningEffort {
	case "", "none", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		return fmt.Errorf("Invalid reasoning effort %q", r.ReasoningEffort)
	}
	return b.changeOpts(host.ModelOpts{ReasoningEffort: &r.ReasoningEffort})
}

func (b *editorBridge) setModelOpts(r editorRequest) error {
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

func (b *editorBridge) changeOpts(opts host.ModelOpts) error {
	return b.switchMain(b.cfg.Provider, b.cfg.ModelName, func() {
		b.prefs.ApplyOpts(&b.settings.Model, opts)
	})
}

// switchMain makes change, then rebuilds the main model as provider/model. If
// that fails the change is undone; otherwise it is saved.
func (b *editorBridge) switchMain(provider, model string, change func()) error {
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
func (b *editorBridge) selectPruner(r editorRequest) error {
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
func (b *editorBridge) selectExplorer(r editorRequest) error {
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

func (b *editorBridge) setFavorite(r editorRequest) error {
	b.prefs.SetFavorite(r.Model, r.On)
	return host.SaveModelPrefs(b.prefs)
}

func (b *editorBridge) setBrowser(r editorRequest) error {
	b.prefs.Browser = &r.On
	return host.SaveModelPrefs(b.prefs)
}

func (b *editorBridge) setMentor(r editorRequest) error {
	b.prefs.SetMentor(r.On, r.Provider, r.Maximizer)
	return host.SaveModelPrefs(b.prefs)
}

func (b *editorBridge) setPruneMode(r editorRequest) error {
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
func (b *editorBridge) setContextLimit(r editorRequest) error {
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
func (b *editorBridge) sideModel(role string, provider, model string) (axon.Model, error) {
	if model == "" {
		return nil, nil
	}
	client, err := b.settings.NewClient(host.OrProvider(provider, b.cfg.Provider), model)
	if err != nil {
		return nil, err
	}
	return client, nil
}

// newMainClient builds the bridge's main model client; a variable so tests
// can make a switch fail.
var newMainClient = func(s axon.Settings, provider, model string) (axon.Model, error) {
	return s.NewModel(provider, model, true)
}

// useModel switches the agent to provider/model, routed to the provider the
// user chose for that model. Nothing is chosen for them.
func (b *editorBridge) useModel(provider, model string) error {
	route := host.ResolveRoute(b.settings, provider, model, b.prefs)
	settings := b.settings.WithRoute(provider, model, route)
	client, err := newMainClient(settings, provider, model)
	if err != nil {
		return err
	}
	b.agent.SetModel(client)
	b.settings, b.route = settings, route
	b.cfg.Provider, b.cfg.ModelName = provider, model
	return nil
}
