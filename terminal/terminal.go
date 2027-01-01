package terminal

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/atakang7/axon/v2/coder/browser"
	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/coder/host"
	envcli "github.com/atakang7/axon/v2/daemon/cli"
	"github.com/atakang7/axon/v2/daemon/client"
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

// openAgent asks this machine's daemon for an agent; a variable so a test can
// bring its own.
var openAgent = func(ctx context.Context, _ host.Launch, ask client.WindowAsk) (io.ReadWriteCloser, error) {
	return envcli.Window(ctx, ask)
}

// Run shows an agent in the terminal. The agent runs elsewhere: this window
// starts no work of its own, and closing it ends none. args are the flags this
// window was started with, for the agent.
//
// Interrupt is deliberately absent from the signal set: in raw mode Ctrl-C
// arrives as a key, and the UI binds it to cancelling the turn rather than
// killing the process. Only a signal the terminal cannot deliver as a
// keystroke should end the program from outside.
func Run(l host.Launch, args []string, updates Updates) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	cwd := l.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	resume := os.Getenv(resumeEnv)
	_ = os.Unsetenv(resumeEnv)

	bridge := &ui.Bridge{}
	// A person is watching, and Ctrl-C ends a turn that has lost its way.
	ask := client.WindowAsk{Dir: cwd, Args: append([]string{"-watched"}, args...), Env: os.Environ()}
	agent := &remote{ctx: ctx, bridge: bridge, cwd: cwd,
		dial: func(ctx context.Context) (io.ReadWriteCloser, error) { return openAgent(ctx, l, ask) }}
	if err := openRemote(agent, resume, l.Given()); err != nil {
		return err
	}
	defer agent.hangup()

	go func() {
		if o := envcli.FindOffer(ctx); len(o.Others) > 0 {
			bridge.Notice(o.String())
		}
	}()

	if os.Getenv("AXON_NO_AUTO_UPDATE") != "1" && host.Version != "dev" {
		go updates.Watch(ctx, bridge.Notice)
	}

	s := &uiSession{agent: agent, cfg: l.Cfg, settings: l.Settings, updates: updates}
	fresh.OnReplaced(func() bool {
		if agent.background() || !bridge.Leave() {
			return false
		}
		_, id := agent.line()
		return os.Setenv(resumeEnv, id) == nil
	})
	return runUI(ctx, bridge, s.options(ctx, bridge))
}

// uiSession backs the terminal UI's controls. The agent saves the choices that
// concern it; cfg and settings follow what the user picks.
type uiSession struct {
	agent    *remote
	cfg      config.Config
	settings axon.Settings
	updates  Updates
}

func (s *uiSession) options(ctx context.Context, bridge *ui.Bridge) ui.Options {
	return ui.Options{
		Update:       func() { go func() { bridge.Notice(s.updates.Install()) }() },
		Env:          func(arg string) { go func() { bridge.Notice(envcli.Command(arg)) }() },
		Agent:        s.agent,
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

		OnModelChanged:     s.modelChanged,
		OnRouteChanged:     s.routeChanged,
		OnModelOptsChanged: s.optsChanged,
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
}

func (s *uiSession) routeChanged(route string) (axon.Settings, error) {
	if err := s.agent.setRoute(route); err != nil {
		return s.settings, err
	}
	provider, model := s.cfg.Provider, s.cfg.ModelName
	s.settings = s.settings.WithPickedRoute(provider, model, host.ResolveRoute(s.settings, provider, model, host.LoadModelPrefs()))
	return s.settings, nil
}

func (s *uiSession) optsChanged(opts host.ModelOpts) (axon.Settings, error) {
	if err := s.agent.setOpts(opts); err != nil {
		return s.settings, err
	}
	m := &s.settings.Model
	opts.Apply(&m.ReasoningEffort, &m.Temperature, &m.Options)
	return s.settings, nil
}

// reportSave wraps a config save for a callback that cannot return its error.
func reportSave(what string, save func(provider, model string) error) func(provider, model string) {
	return func(provider, model string) {
		if err := save(provider, model); err != nil {
			fmt.Fprintf(os.Stderr, "axon: could not save %s: %v\n", what, err)
		}
	}
}
