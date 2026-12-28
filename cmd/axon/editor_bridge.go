package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/bridge"
	"github.com/atakang7/axon/v2/internal/config"
	"github.com/atakang7/axon/v2/internal/ui"
)

// editorBridge is what stands behind an editor's window: the agent and the
// user's choices for it. The line itself is internal/bridge's.
type editorBridge struct {
	conn     *bridge.Conn
	agent    *axon.Agent
	cfg      config.Config
	settings axon.Settings
	trace    *ui.TraceLog
	// prefs are the editor's model choices; route is the provider tag the
	// current model is routed to ("" lets OpenRouter route).
	prefs  modelPrefs
	route  string
	client axon.Model // the main model as it is now
}

// editorRequest is what a request can hold beside what every one has.
type editorRequest struct {
	Type     string `json:"type"`
	Path     string `json:"path"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Mode     string `json:"mode"`
	// Tokens is the context limit a set_context_limit asks for: 0 means no
	// ceiling, a positive count is the ceiling.
	Tokens           int      `json:"tokens"`
	Query            string   `json:"query"`
	On               bool     `json:"on"`
	Route            string   `json:"route"`
	Filter           string   `json:"filter"`
	ReasoningEffort  string   `json:"reasoning_effort"`
	Maximizer        *bool    `json:"maximizer,omitempty"`
	WebSearch        *bool    `json:"web_search,omitempty"`
	ExcludeReasoning *bool    `json:"exclude_reasoning,omitempty"`
	Verbosity        *string  `json:"verbosity,omitempty"`
	Temperature      *float64 `json:"temperature,omitempty"`
	ClearTemp        bool     `json:"clear_temperature,omitempty"`
	ProviderSort     *string  `json:"provider_sort,omitempty"`
	ProviderZDR      *bool    `json:"provider_zdr,omitempty"`
	MiddleOut        *bool    `json:"middle_out,omitempty"`
}

func (b *editorBridge) emit(ctx context.Context, e axon.Event) {
	ev := map[string]any{"kind": e.Kind.String(), "turn": e.Turn, "time": e.Time, "text": e.Text, "tool": e.Tool, "prune": e.Prune, "usage": e.Usage, "session": e.Session}
	if e.Err != nil {
		ev["error"] = e.Err.Error()
	}
	// The plan changes only through todo_write; its result carries the plan
	// so an editor can show it while the turn runs.
	if e.Kind == axon.KindToolResult && e.Tool != nil && e.Tool.Name == "todo_write" && b.agent != nil && b.agent.Session() != nil {
		ev["todos"] = append([]axon.Todo{}, b.agent.Session().Todos...)
	}
	b.conn.Send(map[string]any{"type": "event", "event": ev})
}

func (b *editorBridge) state() any {
	s := b.agent.Session()
	session := map[string]any{"id": s.ID, "path": s.Path(), "cwd": s.Cwd, "title": s.Title, "turn": s.Turn, "messages": len(s.Messages), "edits": s.Edits, "task": s.CurrentTask}
	providers := map[string][]string{}
	for name, p := range b.settings.Providers {
		for model := range p.Models {
			providers[name] = append(providers[name], model)
		}
	}
	sessions := []map[string]any{}
	for _, s := range axon.ListSessions(b.agent.SessionsDir(), b.agent.SessionPath()) {
		item := map[string]any{"id": s.ID, "path": s.Path, "cwd": s.Cwd, "title": s.Title, "turn": s.Turn, "started_at": s.StartedAt, "current": s.Current}
		if fi, err := os.Stat(s.Path); err == nil {
			item["updated_at"] = fi.ModTime()
		}
		sessions = append(sessions, item)
	}
	// An empty pruner_model means the main model decides checkpoints; an
	// empty explorer_model means no explore tool.
	return map[string]any{"provider": b.cfg.Provider, "model": b.cfg.ModelName, "pruner_provider": b.cfg.Pruner.Provider, "pruner_model": b.cfg.Pruner.Model, "explorer_provider": b.cfg.Explorer.Provider, "explorer_model": b.cfg.Explorer.Model, "explorer_models": b.cfg.Explorer.Models,
		"prune_mode": b.settings.Pruner.Mode, "checkpoint_tokens": b.settings.Pruner.Trigger(b.settings.Model.Limit()), "checkpoints": len(s.Checkpoints),
		"context_limit": b.settings.Model.Limit().Resolved(),
		"providers":     providers, "session": session, "session_items": sessions, "busy": false, "usage": map[string]any{"prompt": s.PromptTokens, "completion": s.CompletionTokens, "cost": s.Cost, "cached": s.CachedTokens, "requests": s.Requests, "explorer": s.ExplorerTokens}, "goal": s.ActiveGoalView(), "todos": todosOf(s),
		"favorites": b.prefs.Favorites, "route": b.route, "route_chosen": b.prefs.routeFor(b.cfg.ModelName) != "", "openrouter": isOpenRouterEndpoint(b.settings, b.cfg.Provider),
		"reasoning_effort":  b.settings.Model.ReasoningEffort,
		"exclude_reasoning": b.settings.Model.ExcludeReasoning,
		"web_search":        b.settings.Model.WebSearch,
		"verbosity":         b.settings.Model.Verbosity,
		"temperature":       b.settings.Model.Temperature,
		"provider_sort":     b.settings.Model.ProviderSort,
		"provider_zdr":      b.settings.Model.ProviderZDR,
		"middle_out":        b.settings.Model.MiddleOut,
		"vision":            modelSupportsVision(b.settings, b.cfg.Provider, b.cfg.ModelName),
		"browser":           hasConfiguredBrowserMCP(b.cfg.MCPServers) || browserEnabled(b.prefs),
		"browser_available": hasConfiguredBrowserMCP(b.cfg.MCPServers) || pickBrowserServer() != nil,
		"mentor":            mentorEnabled(b.prefs),
		"mentor_site":       orProvider(b.prefs.MentorSite, "chatgpt"),
		"maximizer":         b.prefs.Maximizer,
		"mentor_available":  discoverMentorServer("") != nil}
}
func runEditorBridge(cfg config.Config, settings axon.Settings, model axon.Model, side sideModels, trace *ui.TraceLog) error {
	return runEditorBridgeWithIO(os.Stdin, os.Stdout, cfg, settings, model, side, trace)
}

func runEditorBridgeWithIO(in io.Reader, out io.Writer, cfg config.Config, settings axon.Settings, model axon.Model, side sideModels, trace *ui.TraceLog) error {
	b := &editorBridge{conn: bridge.New(in, out), cfg: cfg, settings: settings, trace: trace, prefs: loadModelPrefs(), client: trace.Wiretap("main", model)}
	if e, ok := settings.Providers[cfg.Provider]; ok {
		b.route = e.Models[cfg.ModelName].Route // applied at startup by run
	}
	var err error
	b.agent, err = newAgent(cfg, settings, model, side, fanOut(b.emit, trace.Emit), maxIterationsOnce)
	if err != nil {
		return err
	}
	stopLive, err := goLive(settings, b.agent.SessionPath())
	if err != nil {
		b.agent.Close()
		return err
	}
	syncer := &sessionSyncer{sink: runSink(settings)}
	stopPull := pullSessions(syncer.sink, b.agent.SessionsDir(), b.agent.SessionPath)
	defer stopPull()
	defer func() {
		b.agent.Close()
		final := map[string][]byte{}
		stopLive(final)
		syncer.close(final)
	}()
	b.conn.Send(map[string]any{"type": "ready", "state": b.state()})
	for _, w := range cfg.Warnings {
		b.conn.Notice(w)
	}
	spoken := make(chan bridge.Spoken)
	stopVoice := watchVoiceInbox(context.Background(), func() voicePresence {
		cwd, _ := os.Getwd()
		return voicePresence{PID: os.Getpid(), Cwd: cwd, Topic: sessionTopic(b.agent.SessionPath(), cwd), Busy: b.conn.Busy()}
	}, spoken)
	defer stopVoice()
	return b.conn.Serve(bridge.Host{
		State:  b.state,
		Spoken: spoken,
		After:  func() { syncer.turnDone(b.agent.SessionPath()) },
		Do: func(q bridge.Request) (any, error) {
			var r editorRequest
			if err := q.Into(&r); err != nil {
				return nil, err
			}
			return b.command(r)
		},
		Step: func(ctx context.Context, t bridge.Turn) error {
			_, err := b.agent.StepWithImages(ctx, t.Text, t.Images)
			if errors.Is(err, axon.ErrInterrupted) {
				return context.Canceled
			}
			return err
		},
	})
}

// command does what the editor asks between turns. One that is refused leaves
// the user's choices as they were.
func (b *editorBridge) command(r editorRequest) (reply any, err error) {
	// Another process (the CLI, a hand edit) may have changed models.json since
	// this bridge started; every setter saves the whole file, so start from disk.
	b.prefs = loadModelPrefs()
	was := *b
	defer func() {
		if err == nil {
			return
		}
		if b.client != was.client {
			b.agent.SetModel(was.client)
		}
		*b = was
	}()
	switch r.Type {
	case "context":
		// The next request as the model will see it, block by block. Commands
		// only run between turns, so the session is not being written to.
		return b.agent.ContextSnapshot(), nil
	case "get_state":
		return nil, nil
	case "history":
		// The current session's log as recorded, for an editor that did not
		// watch it happen.
		return historyOf(b.agent.Session()), nil
	case "reset":
		b.agent.Reset()
		_ = b.agent.Session().Save() // the next message saves it too
		return nil, nil
	case "switch_session":
		if err := b.agent.SwitchSession(r.Path); err != nil {
			return nil, err
		}
		_ = b.agent.Session().Save()
		return nil, nil
	case "change_cwd":
		_, err := b.agent.Cd(r.Path)
		return nil, err
	case "undo":
		if _, ok := b.agent.Undo(); !ok {
			return nil, errors.New("No edit could be restored")
		}
		return nil, nil
	case "set_prune_mode":
		mode := axon.PruneMode(r.Mode)
		if !mode.Valid() {
			return nil, errors.New("Invalid prune mode")
		}
		b.agent.SetPruneMode(mode)
		b.settings.Pruner.Mode = mode
		return nil, nil
	case "set_context_limit":
		// The governor reads this every request, so the next one obeys it.
		// Zero is a real choice — no ceiling — and is saved as 0, not removed.
		if r.Tokens < 0 {
			return nil, errors.New("Context limit must be 0 (no limit) or a token count")
		}
		if err := config.SaveContextLimit(r.Tokens); err != nil {
			return nil, err
		}
		b.agent.SetContextLimit(r.Tokens)
		limit := r.Tokens
		b.settings.Model.ContextLimit = &limit
		return nil, nil
	case "models":
		models, err := loadCatalog(context.Background())
		if err != nil {
			return nil, err
		}
		return map[string]any{"models": searchCatalog(models, r.Query, b.prefs.Favorites, 1000, r.Filter == "free"), "favorites": favoriteModels(models, b.prefs.Favorites), "free": freeModels(models)}, nil
	case "favorite":
		b.prefs.setFavorite(r.Model, r.On)
		return nil, saveModelPrefs(b.prefs)
	case "set_browser":
		on := r.On
		b.prefs.Browser = &on
		return nil, saveModelPrefs(b.prefs)
	case "set_mentor":
		on := r.On
		b.prefs.Mentor = &on
		if r.Provider != "" {
			b.prefs.MentorSite = r.Provider
		}
		if r.Maximizer != nil {
			b.prefs.Maximizer = *r.Maximizer
		}
		return nil, saveModelPrefs(b.prefs)
	case "endpoints":
		model := r.Model
		if model == "" {
			model = b.cfg.ModelName
		}
		eps, err := fetchEndpoints(context.Background(), model)
		if err != nil {
			return nil, err
		}
		u := profileOf(b.agent.Session())
		// Ranking fills each endpoint's cost and eligibility for display only.
		// It never picks one: the provider is the user's remembered choice.
		rankEndpoints(eps, u)
		return map[string]any{"model": model, "endpoints": eps, "route": b.route,
			"profile": map[string]float64{"input": u.Input, "output": u.Output, "hit_rate": u.HitRate}}, nil
	case "select_route":
		b.prefs.Routes = maps.Clone(b.prefs.Routes)
		b.prefs.Provider = b.cfg.Provider
		b.prefs.setRoute(b.cfg.ModelName, r.Route)
		if err := b.useModel(b.cfg.Provider, b.cfg.ModelName); err != nil {
			return nil, err
		}
		return nil, saveModelPrefs(b.prefs)
	case "set_reasoning_effort":
		switch r.ReasoningEffort {
		case "", "none", "minimal", "low", "medium", "high", "xhigh", "max":
		default:
			return nil, fmt.Errorf("Invalid reasoning effort %q", r.ReasoningEffort)
		}
		b.prefs.ReasoningEffort = r.ReasoningEffort
		b.settings.Model.ReasoningEffort = r.ReasoningEffort
		if err := b.useModel(b.cfg.Provider, b.cfg.ModelName); err != nil {
			return nil, err
		}
		return nil, saveModelPrefs(b.prefs)
	case "set_openrouter_opts":
		if r.WebSearch != nil {
			b.prefs.WebSearch = *r.WebSearch
			b.settings.Model.WebSearch = *r.WebSearch
		}
		if r.ExcludeReasoning != nil {
			b.prefs.ExcludeReasoning = *r.ExcludeReasoning
			b.settings.Model.ExcludeReasoning = *r.ExcludeReasoning
		}
		if r.Verbosity != nil {
			switch *r.Verbosity {
			case "", "low", "medium", "high", "max":
				b.prefs.Verbosity = *r.Verbosity
				b.settings.Model.Verbosity = *r.Verbosity
			default:
				return nil, fmt.Errorf("Invalid verbosity %q", *r.Verbosity)
			}
		}
		if r.ClearTemp {
			b.prefs.Temperature = nil
			b.settings.Model.Temperature = nil
		} else if r.Temperature != nil {
			v := *r.Temperature
			b.prefs.Temperature = &v
			b.settings.Model.Temperature = &v
		}
		if r.ProviderSort != nil {
			switch *r.ProviderSort {
			case "", "price", "throughput", "latency":
				b.prefs.ProviderSort = *r.ProviderSort
				b.settings.Model.ProviderSort = *r.ProviderSort
			default:
				return nil, fmt.Errorf("Invalid provider sort %q", *r.ProviderSort)
			}
		}
		if r.ProviderZDR != nil {
			b.prefs.ProviderZDR = *r.ProviderZDR
			b.settings.Model.ProviderZDR = *r.ProviderZDR
		}
		if r.MiddleOut != nil {
			b.prefs.MiddleOut = *r.MiddleOut
			b.settings.Model.MiddleOut = *r.MiddleOut
		}
		if err := b.useModel(b.cfg.Provider, b.cfg.ModelName); err != nil {
			return nil, err
		}
		return nil, saveModelPrefs(b.prefs)
	case "select_model":
		// Switching models restores the provider remembered for that model.
		b.prefs.Provider = r.Provider
		b.prefs.useRouteFor(r.Model)
		if err := b.useModel(r.Provider, r.Model); err != nil {
			return nil, err
		}
		return nil, saveModelPrefs(b.prefs)
	case "select_pruner":
		// An empty model hands checkpoints back to the main model.
		model, err := b.sideModel("pruner", r)
		if err != nil {
			return nil, err
		}
		if err := config.SavePruner(r.Provider, r.Model); err != nil {
			return nil, err
		}
		b.agent.SetPrunerModel(model)
		b.cfg.Pruner = config.PrunerRef{Provider: r.Provider, Model: r.Model}
		return nil, nil
	case "select_explorer":
		// The chosen model leads the pool; the configured pool follows it.
		// An empty model turns the explore tool off.
		ref := config.ExplorerRef{Provider: r.Provider, Model: r.Model}
		var pool []axon.Model
		if r.Model != "" {
			for _, id := range append([]string{r.Model}, b.cfg.Explorer.Models...) {
				if id == r.Model && len(pool) > 0 {
					continue
				}
				m, err := b.sideModel("explorer", editorRequest{Provider: r.Provider, Model: id})
				if err != nil {
					return nil, err
				}
				pool = append(pool, m)
				if id != r.Model {
					ref.Models = append(ref.Models, id)
				}
			}
		}
		if err := config.SaveExplorer(r.Provider, r.Model); err != nil {
			return nil, err
		}
		b.agent.SetExplorerModels(pool...)
		b.cfg.Explorer = ref
		return nil, nil
	default:
		return nil, fmt.Errorf("Unknown editor command %q", r.Type)
	}
}

// sideModel builds the client for a pruner or explorer choice; an empty model
// is a nil client, the role's default. A model without a provider takes the
// main model's.
func (b *editorBridge) sideModel(role string, r editorRequest) (axon.Model, error) {
	if r.Model == "" {
		return nil, nil
	}
	client, err := b.settings.NewClient(orProvider(r.Provider, b.cfg.Provider), r.Model)
	if err != nil {
		return nil, err
	}
	return b.trace.Wiretap(role, client), nil
}

// useModel switches the agent to provider/model, routed to the provider the
// user chose for that model. Nothing is chosen for them.
// newMainClient builds the bridge's main model client; a variable so tests
// can make a switch fail.
var newMainClient = func(s axon.Settings, provider, model string) (axon.Model, error) {
	return s.NewFreeFirstClient(provider, model)
}

func (b *editorBridge) useModel(provider, model string) error {
	route := resolveRoute(b.settings, provider, model, b.prefs)
	settings := b.settings.WithRoute(provider, model, route)
	client, err := newMainClient(settings, provider, model)
	if err != nil {
		return err
	}
	b.client = b.trace.Wiretap("main", client)
	b.agent.SetModel(b.client)
	b.settings, b.route = settings, route
	b.cfg.Provider, b.cfg.ModelName = provider, model
	return nil
}

// favoriteModels returns the catalog entries of the favourites, in their order.
func favoriteModels(models []catalogModel, favorites []string) []catalogModel {
	byID := map[string]catalogModel{}
	for _, m := range models {
		byID[m.ID] = m
	}
	var out []catalogModel
	for _, id := range favorites {
		if m, ok := byID[id]; ok {
			out = append(out, m)
		} else {
			out = append(out, catalogModel{ID: id, Name: id})
		}
	}
	return out
}
