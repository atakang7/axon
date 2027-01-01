package terminal

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/coder/browser"
	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/serve"
	envcli "github.com/atakang7/axon/v2/daemon/cli"
	"github.com/atakang7/axon/v2/internal/fresh"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/terminal/ui"
)

// Updates is how the program around the window replaces itself.
type Updates struct {
	Install func() string                                  // now; says how it went
	Watch   func(ctx context.Context, notice func(string)) // until ctx ends
}

// runUI is ui.Run; a variable so a test can drive the options without a terminal.
var runUI = ui.Run

// resumeEnv names the session a replaced window hands to its successor.
const resumeEnv = "AXON_RESUME_SESSION"

// Run starts the full terminal UI.
//
// Interrupt is deliberately absent from the signal set: in raw mode Ctrl-C
// arrives as a key, and the UI binds it to cancelling the turn rather than
// killing the process. Only a signal the terminal cannot deliver as a
// keystroke should end the program from outside.
func Run(l host.Launch, updates Updates) (runErr error) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	bridge := &ui.Bridge{}

	// Unbounded: a human is watching, and Ctrl-C ends a turn that has lost
	// its way. See maxIterationsOnce for why -prompt is not given the same
	// freedom.
	srv := serve.New(ctx, l)
	srv.Limit = 0
	srv.Listen()

	here, there := net.Pipe()
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = srv.Serve(there)
	}()

	ab := newACPBridge(bridge)
	acpAgent, err := acp.Dial(ctx, here, acp.Window{
		Info:   acp.Info{Name: "axon-terminal", Version: host.Version},
		Meta:   json.RawMessage(`{"axon":{}}`),
		Update: ab.update,
		Extra:  ab.extra,
	})
	if err != nil {
		_ = here.Close()
		<-served
		srv.Close()
		return err
	}

	cleanup := func(sessionID string) {
		if sessionID != "" {
			_ = acpAgent.Cancel(sessionID)
		}
		go acpAgent.Hangup()
		<-served
		srv.Close()
	}

	cwd := l.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	meta, _ := json.Marshal(map[string]any{"axon": map[string]any{"path": l.Given()}})
	var opened acp.Opened
	resume := os.Getenv(resumeEnv)
	_ = os.Unsetenv(resumeEnv)
	if resume != "" && acpAgent.Call(ctx, acp.MethodResume, acp.Open{SessionID: resume, Cwd: cwd, MCPServers: []acp.MCPServer{}}, &opened) == nil {
		opened.SessionID = resume
	} else if err := acpAgent.Call(ctx, acp.MethodNew, acp.Open{Cwd: cwd, MCPServers: []acp.MCPServer{}, Meta: meta}, &opened); err != nil {
		cleanup("")
		return err
	}
	defer cleanup(opened.SessionID)

	agent := srv.Agent(opened.SessionID)

	go func() {
		if o := envcli.FindOffer(ctx); len(o.Others) > 0 {
			bridge.Notice(o.String())
		}
	}()

	if os.Getenv("AXON_NO_AUTO_UPDATE") != "1" && host.Version != "dev" {
		go updates.Watch(ctx, bridge.Notice)
	}

	s := &uiSession{
		agent:     agent,
		acpAgent:  acpAgent,
		sessionID: opened.SessionID,
		cfg:       l.Cfg,
		settings:  l.Settings,
		updates:   updates,
	}
	fresh.OnReplaced(func() bool {
		if (agent != nil && agent.BackgroundRunning()) || !bridge.Leave() {
			return false
		}
		return os.Setenv(resumeEnv, opened.SessionID) == nil
	})
	return runUI(ctx, bridge, s.options(ctx, bridge))
}

// uiSession backs the terminal UI's controls: it saves each choice and applies
// it to the running agent. cfg and settings follow what the user picks.
type uiSession struct {
	agent     *axon.Agent
	acpAgent  *acp.Agent
	sessionID string
	cfg       config.Config
	settings  axon.Settings
	updates   Updates
}

func (s *uiSession) options(ctx context.Context, bridge *ui.Bridge) ui.Options {
	return ui.Options{
		Update:       func() { go func() { bridge.Notice(s.updates.Install()) }() },
		Env:          func(arg string) { go func() { bridge.Notice(envcli.Command(arg)) }() },
		Agent:        s.agent,
		Step:         s.step,
		Interrupt:    s.interrupt,
		Context:      ctx,
		ModelName:    s.cfg.ModelName,
		PrunerName:   s.cfg.Pruner.Model,
		ExplorerName: s.cfg.Explorer.Model,
		AgentName:    s.cfg.Name,
		Version:      host.Version,
		Settings:     s.settings,
		State:        s.state(),

		FetchModels:    s.models,
		FetchEndpoints: s.endpoints,

		OnModelChanged:        s.modelChanged,
		OnPrunerChanged:       reportSave("pruner", config.SavePruner),
		OnExplorerChanged:     reportSave("explorer", config.SaveExplorer),
		OnRouteChanged:        s.routeChanged,
		OnModelOptsChanged:    s.optsChanged,
		OnContextLimitChanged: s.contextLimitChanged,
		OnFavoriteChanged: func(model string, on bool) error {
			return host.UpdatePrefs(func(p *host.ModelPrefs) { p.SetFavorite(model, on) })
		},
		OnMentorChanged: func(on bool, site string, maximizer *bool) error {
			return host.UpdatePrefs(func(p *host.ModelPrefs) { p.SetMentor(on, site, maximizer) })
		},
		OnBrowserChanged: func(on bool) error {
			return host.UpdatePrefs(func(p *host.ModelPrefs) { p.Browser = &on })
		},
		OnThemeChanged: func(theme string) error {
			return host.UpdatePrefs(func(p *host.ModelPrefs) { p.Theme = theme })
		},
	}
}

func (s *uiSession) step(ctx context.Context, input string) error {
	var done acp.Done
	err := s.acpAgent.Call(ctx, acp.MethodPrompt, acp.Prompt{
		SessionID: s.sessionID,
		Prompt:    []acp.Block{acp.Text(input)},
	}, &done)
	if err != nil {
		return err
	}
	if done.StopReason == acp.StopCancelled {
		return axon.ErrInterrupted
	}
	return nil
}

func (s *uiSession) interrupt() {
	_ = s.acpAgent.Cancel(s.sessionID)
}

// state is what the UI's controls show at startup.
func (s *uiSession) state() ui.UIState {
	prefs, m := host.LoadModelPrefs(), s.settings.Model
	configured := browser.HasConfiguredBrowserMCP(s.cfg.MCPServers)
	return ui.UIState{
		Provider:         s.cfg.Provider,
		Route:            s.settings.Providers[s.cfg.Provider].Models[s.cfg.ModelName].Route,
		OpenRouter:       host.IsOpenRouterEndpoint(s.settings, s.cfg.Provider),
		ReasoningEffort:  m.ReasoningEffort,
		Temperature:      m.Temperature,
		ModelControls:    s.settings.ModelControls(s.cfg.Provider),
		ModelOptions:     host.EffectiveModelOptions(m),
		Browser:          configured || browser.Enabled(prefs.Browser),
		BrowserAvailable: configured || browser.PickServer() != nil,
		Mentor:           host.MentorEnabled(prefs),
		MentorSite:       host.OrProvider(prefs.MentorSite, "chatgpt"),
		Maximizer:        prefs.Maximizer,
		MentorAvailable:  browser.DiscoverMentorServer("") != nil,
		Theme:            prefs.Theme,
		Favorites:        append([]string{}, prefs.Favorites...),
	}
}

// models lists what /model offers: the configured models, then OpenRouter's
// catalog when one of the providers is OpenRouter.
func (s *uiSession) models(ctx context.Context, query string, freeOnly bool) ([]ui.CatalogItem, error) {
	prefs := host.LoadModelPrefs()
	favorite := map[string]bool{}
	for _, f := range prefs.Favorites {
		favorite[f] = true
	}
	var out []ui.CatalogItem
	seen := map[string]bool{}
	add := func(item ui.CatalogItem) {
		key := item.Provider + "/" + item.ID
		if seen[key] {
			return
		}
		seen[key] = true
		item.Favorite = favorite[item.ID]
		out = append(out, item)
	}

	openRouter := ""
	for name, provider := range s.settings.Providers {
		if openRouter == "" && host.IsOpenRouterEndpoint(s.settings, name) {
			openRouter = name
		}
		if freeOnly {
			continue
		}
		for _, id := range provider.ModelNames() {
			if strings.Contains(strings.ToLower(name+"/"+id), strings.ToLower(query)) {
				add(ui.CatalogItem{Provider: name, ID: id, Name: id})
			}
		}
	}
	if openRouter == "" {
		return out, nil
	}
	// Without the catalog the configured models still work.
	catalog, err := host.LoadCatalog(ctx)
	if err != nil {
		return out, nil
	}
	for _, m := range host.SearchCatalog(catalog, query, prefs.Favorites, 300, freeOnly) {
		add(ui.CatalogItem{
			Provider:        openRouter,
			ID:              m.ID,
			Name:            m.Name,
			Context:         m.Context,
			PromptPrice:     m.Prompt,
			CompletionPrice: m.Completion,
			Tools:           m.Tools,
			Vision:          m.Vision,
			Free:            host.IsFree(m),
		})
	}
	return out, nil
}

func (s *uiSession) endpoints(ctx context.Context, model string) ([]ui.RouteOption, error) {
	eps, err := host.FetchEndpoints(ctx, model)
	if err != nil {
		return nil, err
	}
	host.RankEndpoints(eps, host.ProfileOf(s.agent.Session()))
	out := make([]ui.RouteOption, 0, len(eps))
	for _, ep := range eps {
		out = append(out, ui.RouteOption{
			Tag:             ep.Tag,
			ProviderName:    ep.Provider,
			Context:         ep.Context,
			PromptPrice:     ep.Prompt,
			CompletionPrice: ep.Completion,
			Throughput:      ep.Speed,
		})
	}
	return out, nil
}

func (s *uiSession) modelChanged(provider, model string) {
	s.cfg.Provider = host.OrProvider(provider, s.cfg.Provider)
	s.cfg.ModelName = model
	reportSave("model", config.SaveModel)(s.cfg.Provider, model)
	_ = host.UpdatePrefs(func(p *host.ModelPrefs) {
		p.Provider = s.cfg.Provider
		p.UseRouteFor(model)
	})
}

func (s *uiSession) routeChanged(route string) (axon.Settings, error) {
	err := host.UpdatePrefs(func(p *host.ModelPrefs) {
		p.Provider = s.cfg.Provider
		p.SetRoute(s.cfg.ModelName, route)
	})
	if err != nil {
		return s.settings, err
	}
	return s.rebuildModel(s.settings)
}

func (s *uiSession) optsChanged(opts host.ModelOpts) (axon.Settings, error) {
	next := s.settings
	if err := host.UpdatePrefs(func(p *host.ModelPrefs) { p.ApplyOpts(&next.Model, opts) }); err != nil {
		return s.settings, err
	}
	return s.rebuildModel(next)
}

func (s *uiSession) contextLimitChanged(tokens int) error {
	if err := config.SaveContextLimit(tokens); err != nil {
		return err
	}
	s.settings.Model.ContextLimit = &tokens
	return nil
}

// rebuildModel points the agent at the current model under next, and keeps
// next only if that worked.
func (s *uiSession) rebuildModel(next axon.Settings) (axon.Settings, error) {
	provider, model := s.cfg.Provider, s.cfg.ModelName
	routed := next.WithRoute(provider, model, host.ResolveRoute(next, provider, model, host.LoadModelPrefs()))
	client, err := routed.NewModel(provider, model, true)
	if err != nil {
		return next, err
	}
	s.agent.SetModel(client)
	s.settings = routed
	return routed, nil
}

// reportSave wraps a config save for a callback that cannot return its error.
func reportSave(what string, save func(provider, model string) error) func(provider, model string) {
	return func(provider, model string) {
		if err := save(provider, model); err != nil {
			fmt.Fprintf(os.Stderr, "axon: could not save %s: %v\n", what, err)
		}
	}
}
