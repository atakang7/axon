// Command axon is a terminal coding agent built on the axon runtime.
//
// axon owns the loop: streaming the model, dispatching tools, persisting an
// append-only session, and pruning context under pressure. axon owns the
// product around it — resolving which model to talk to, the role text that
// makes it a coding agent, and the terminal it talks through.
//
// This file is wiring and nothing else. Every decision it makes is delegated:
// configuration to internal/config, presentation to internal/ui, and the loop
// itself to axon. If logic accumulates here, it belongs in one of those.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"

	axon "github.com/atakang7/axon/v2/runtime"

	"github.com/atakang7/axon/v2/coding/browser"
	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/coding/ui"
	envcli "github.com/atakang7/axon/v2/env/cli"
	"github.com/atakang7/axon/v2/voice"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "axon: %v\n", err)
		exit(1)
	}
}

// exit is os.Exit; a variable so a test can run main without ending.
var exit = os.Exit

// Build metadata, injected at link time by goreleaser.
//
// DEPLOYMENT COUPLING: the names of these three variables are written into
// the ldflags in .goreleaser.yaml. Renaming one here does not break the
// build — the linker ignores a -X for a symbol that does not exist — it just
// silently stops being set. Change both files together.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

const commandList = `axon            start in this folder
axon <command>  context, costmap, env, help, memory, sink-put, stats,
                timemap, update, version, voice, who, world`

func run() error {
	cleanupOldBinary()
	if len(os.Args) > 1 && os.Args[1] == "context" {
		return contextCmd(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "world" {
		return worldCmd(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "memory" {
		return memoryCmd(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "costmap" {
		return costmapCmd(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "update" {
		return updateCmd(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "stats" {
		return statsCmd(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "env" {
		return envcli.Run(os.Args[2:], envcli.Hooks{
			Version:         version,
			StartAutoUpdate: startAutoUpdate,
			CheckUpdate:     checkDaemonUpdate,
			WorkerFactory:   newControlWorkerFactory,
		})
	}
	if len(os.Args) > 1 && os.Args[1] == "voice" {
		return voice.Run(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "who" {
		settings, err := axon.Load()
		if err != nil {
			return err
		}
		return runWho(settings)
	}
	if len(os.Args) > 1 && os.Args[1] == "sink-put" {
		return runSinkPut(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "timemap" {
		return timemapCmd(os.Args[2:])
	}
	startAutoUpdate()
	var (
		configPath   = flag.String("config", "", "path to a config file, instead of the usual cascade")
		prompt       = flag.String("prompt", "", "run one prompt non-interactively and exit")
		workerMode   = flag.Bool("worker", false, "run as a headless voice-managed worker (stays listening to voice inbox)")
		newSession   = flag.Bool("new", false, "start a brand-new session instead of resuming the folder's latest session")
		noReasoning  = flag.Bool("no-reasoning", false, "disable model reasoning tokens at the API level")
		stdioMode    = flag.Bool("stdio", false, "run the axon UI JSON bridge")
		acpMode      = flag.Bool("acp", false, "run as an ACP v1 agent over stdio")
		contextLimit = flag.Int("context-limit", -1, "input-token ceiling for one request; 0 means no limit (-1 leaves it to the config)")
		showVersion  = flag.Bool("version", false, "print the version and exit")
		agentMode    = flag.String("mode", "", "how the agent works: default, or agile (short structured thinking, fast actions); also AXON_MODE or \"mode\" in models.json")
	)
	flag.Parse()

	switch word := flag.Arg(0); {
	case word == "version" && flag.NArg() == 1:
		*showVersion = true
	case word == "help" && flag.NArg() == 1:
		fmt.Println(commandList)
		flag.CommandLine.SetOutput(os.Stdout)
		flag.PrintDefaults()
		return nil
	case word != "":
		// Dropping it silently would start something the user did not ask for.
		return fmt.Errorf("unknown command %q; to run one prompt: axon -prompt \"...\"\n%s", word, commandList)
	}
	if *showVersion {
		fmt.Printf("axon %s (%s, built %s)\n", version, commit, date)

		return nil
	}
	if (*acpMode && *stdioMode) || (*stdioMode && *prompt != "") {
		return errors.New("choose only one of --stdio, --acp, --prompt")
	}
	if *acpMode && *prompt != "" {
		return errors.New("--acp and --prompt cannot be used together")
	}
	if *contextLimit < -1 {
		return fmt.Errorf("-context-limit %d is not a size: use 0 for no limit, or a token count", *contextLimit)
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		if errors.Is(err, config.ErrNoModel) {
			return errors.New(onboarding)
		}

		return err
	}

	// axon owns providers, credentials and every runtime knob. axon's
	// config says which provider and model to use; axon's says where they
	// live and how they are authenticated.
	settings, err := axon.Load()
	if err != nil {
		if errors.Is(err, axon.ErrMissingConfig) || errors.Is(err, axon.ErrMissingEnv) {
			return fmt.Errorf("%w\n\n%s", err, axonSetup)
		}

		return err
	}

	// The context limit is the one runtime knob axon's config and its
	// command line both carry, because it is the one people change to match a
	// model they just switched to. -context-limit wins over axon.yaml,
	// which wins over axon's own model.context_limit.
	if *contextLimit >= 0 {
		limit := *contextLimit
		settings.Model.ContextLimit = &limit
	}
	if cfg.ContextLimit != nil && *contextLimit < 0 {
		limit := *cfg.ContextLimit
		settings.Model.ContextLimit = &limit
	}
	// A model picked in the editor overrides the config's, and the provider the
	// user chose for that model is applied.
	prefs := loadModelPrefs()
	if prefs.Model != "" {
		if prefs.Provider != "" {
			cfg.Provider = prefs.Provider
		}
		cfg.ModelName = prefs.Model
	}
	// AXON_MODEL pins a model for one run (a specialised agent such as a
	// video factory needs a model that can see), over the editor's pick.
	if m := strings.TrimSpace(os.Getenv("AXON_MODEL")); m != "" {
		cfg.ModelName = m
		prefs.Route = ""
	}
	if route := resolveRoute(settings, cfg.Provider, cfg.ModelName, prefs); route != "" {
		settings = settings.WithRoute(cfg.Provider, cfg.ModelName, route)
	}
	if prefs.ReasoningEffort != "" {
		settings.Model.ReasoningEffort = prefs.ReasoningEffort
	}
	if prefs.ExcludeReasoning {
		settings.Model.ExcludeReasoning = true
	}
	if prefs.WebSearch {
		settings.Model.WebSearch = true
	}
	if prefs.Verbosity != "" {
		settings.Model.Verbosity = prefs.Verbosity
	}
	if prefs.Temperature != nil {
		settings.Model.Temperature = prefs.Temperature
	}
	if prefs.ProviderSort != "" {
		settings.Model.ProviderSort = prefs.ProviderSort
	}
	if prefs.ProviderZDR {
		settings.Model.ProviderZDR = true
	}
	if prefs.MiddleOut {
		settings.Model.MiddleOut = true
	}
	if *noReasoning {
		settings.Model.ExcludeReasoning = true
		settings.Model.ReasoningEffort = "none"
	}
	mode := resolveMode(*agentMode)
	// applyMode lowers the effort for agile mode unless one was already
	// chosen in the config or the editor.
	if err := applyMode(&cfg, &settings, mode); err != nil {
		return err
	}

	if settings.Meter, err = startMeter(settings); err != nil {
		return err
	}

	model, err := settings.NewFreeFirstClient(cfg.Provider, cfg.ModelName)
	if err != nil {
		return err
	}

	for _, w := range cfg.Warnings {
		fmt.Fprintf(os.Stderr, "axon: %s\n", w)
	}

	// The trace log is a third, unfiltered event sink alongside whichever
	// renderer the mode below picks. It never fails the run: a broken cache
	// dir means no trace, not no axon.
	trace, err := ui.NewTraceLog(ui.DefaultTracePath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "axon: trace log disabled: %v\n", err)
	}
	defer trace.Close()
	if path := trace.Path(); path != "" {
		fmt.Fprintf(os.Stderr, "axon: trace: %s\n", path)
	}

	// Tapping the models here, at the one place they are resolved, is what
	// puts the actual prompts in the trace. The side models are tapped too:
	// what a checkpoint kept and what the explorer read are as worth auditing
	// as the agent's own requests.
	model = trace.Wiretap("main", model)
	side, err := resolveSideModels(cfg, settings, trace)
	if err != nil {
		return err
	}

	cwd, _ := os.Getwd()
	trace.Describe(ui.RunInfo{
		Version:          version,
		Provider:         cfg.Provider,
		Model:            cfg.ModelName,
		PrunerProvider:   cfg.Pruner.Provider,
		PrunerModel:      cfg.Pruner.Model,
		ExplorerProvider: cfg.Explorer.Provider,
		ExplorerModel:    cfg.Explorer.Model,
		Cwd:              cwd,
	})

	if *stdioMode {
		return runEditorBridge(cfg, settings, model, side, trace)
	}
	if *acpMode {
		return runACP(cfg, settings, model, side, trace)
	}

	if *workerMode {
		return runWorker(cfg, settings, model, side, trace, *prompt, *newSession)
	}
	if *prompt != "" {
		return runOnce(cfg, settings, model, side, trace, *prompt)
	}

	return runInteractive(cfg, settings, model, side, trace)
}

// runInteractive starts the full terminal UI.
//
// Interrupt is deliberately absent from the signal set: in raw mode Ctrl-C
// arrives as a key, and the UI binds it to cancelling the turn rather than
// killing the process. Only a signal the terminal cannot deliver as a
// keystroke should end the program from outside.
func runInteractive(cfg config.Config, settings axon.Settings, model axon.Model, side sideModels, trace *ui.TraceLog) (runErr error) {
	start := time.Now()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	bridge := &ui.Bridge{}

	// Unbounded: a human is watching, and Ctrl-C ends a turn that has lost
	// its way. See maxIterationsOnce for why -prompt is not given the same
	// freedom.
	agent, err := newAgent(cfg, settings, model, side, fanOut(bridge.Emit, trace.Emit), 0)
	if err != nil {
		return err
	}
	stopLive, liveErr := goLive(settings, agent.SessionPath())
	defer func() {
		agent.Close()
		final := map[string][]byte{}
		if liveErr == nil && stopLive != nil {
			stopLive(final)
		}
		finishRun(cfg, settings, agent.SessionPath(), start, runErr, final)
	}()

	go func() {
		if o := envcli.FindOffer(ctx); len(o.Others) > 0 {
			bridge.Notice(o.String())
		}
	}()

	voiceCtx, stopVoice := context.WithCancel(ctx)
	defer stopVoice()
	var voiceBusy atomic.Bool
	fromVoice := make(chan voice.Request)
	go voice.WatchInbox(voiceCtx, func() voice.Presence {
		cwd, _ := os.Getwd()
		return voice.Presence{
			PID:   os.Getpid(),
			Cwd:   cwd,
			Topic: sessionTopic(agent.SessionPath(), cwd),
			Busy:  voiceBusy.Load(),
		}
	}, fromVoice)
	go func() {
		for {
			select {
			case <-voiceCtx.Done():
				return
			case req := <-fromVoice:
				voiceBusy.Store(true)
				bridge.Notice("Axon Voice: " + req.Text)
				res, stepErr := agent.Step(voiceCtx, req.Text)
				voiceBusy.Store(false)
				if req.Reply != "" {
					replyText := res.Assistant
					if stepErr != nil {
						replyText = stepErr.Error()
					}
					_ = atomicfile.Write(req.Reply, []byte(replyText), 0o600)
				}
			}
		}
	}()

	if os.Getenv("AXON_NO_AUTO_UPDATE") != "1" && version != "dev" {
		ticker := time.NewTicker(releaseCheckEvery)
		defer ticker.Stop()
		go watchReleases(ctx, ticker.C, bridge.Notice, installUpdate)
	}

	prefs := loadModelPrefs()
	curRoute := ""
	if e, ok := settings.Providers[cfg.Provider]; ok {
		curRoute = e.Models[cfg.ModelName].Route
	}
	curCfg := cfg
	curSettings := settings

	rebuildModel := func(s axon.Settings, provider, modelName string) (axon.Settings, error) {
		p := loadModelPrefs()
		route := resolveRoute(s, provider, modelName, p)
		nextSettings := s.WithRoute(provider, modelName, route)
		client, err := nextSettings.NewFreeFirstClient(provider, modelName)
		if err != nil {
			return s, err
		}
		agent.SetModel(trace.Wiretap("main", client))
		curSettings = nextSettings
		return nextSettings, nil
	}

	return runUI(ctx, bridge, ui.Options{
		Update:       func() { go func() { bridge.Notice(installUpdate()) }() },
		Env:          func(arg string) { go func() { bridge.Notice(envcli.Command(arg)) }() },
		Agent:        agent,
		Context:      ctx,
		ModelName:    cfg.ModelName,
		PrunerName:   cfg.Pruner.Model,
		ExplorerName: cfg.Explorer.Model,
		AgentName:    cfg.Name,
		Version:      version,
		Settings:     settings,
		State: ui.UIState{
			Provider:         cfg.Provider,
			Route:            curRoute,
			OpenRouter:       isOpenRouterEndpoint(settings, cfg.Provider),
			ReasoningEffort:  settings.Model.ReasoningEffort,
			ExcludeReasoning: settings.Model.ExcludeReasoning,
			WebSearch:        settings.Model.WebSearch,
			Verbosity:        settings.Model.Verbosity,
			Temperature:      settings.Model.Temperature,
			ProviderSort:     settings.Model.ProviderSort,
			ProviderZDR:      settings.Model.ProviderZDR,
			MiddleOut:        settings.Model.MiddleOut,
			Browser:          browser.HasConfiguredBrowserMCP(cfg.MCPServers) || browser.Enabled(prefs.Browser),
			BrowserAvailable: browser.HasConfiguredBrowserMCP(cfg.MCPServers) || browser.PickServer() != nil,
			Mentor:           mentorEnabled(prefs),
			MentorSite:       orProvider(prefs.MentorSite, "chatgpt"),
			Maximizer:        prefs.Maximizer,
			MentorAvailable:  browser.DiscoverMentorServer("") != nil,
			Theme:            prefs.Theme,
			Favorites:        append([]string{}, prefs.Favorites...),
		},
		FetchModels: func(fctx context.Context, query string, freeOnly bool) ([]ui.CatalogItem, error) {
			p := loadModelPrefs()
			fav := map[string]bool{}
			for _, f := range p.Favorites {
				fav[f] = true
			}
			var out []ui.CatalogItem
			seen := map[string]bool{}
			orProviderName := ""
			for name, prov := range curSettings.Providers {
				if isOpenRouterEndpoint(curSettings, name) && orProviderName == "" {
					orProviderName = name
				}
				if freeOnly {
					continue
				}
				for _, mName := range prov.ModelNames() {
					if query != "" && !strings.Contains(strings.ToLower(name+"/"+mName), strings.ToLower(query)) {
						continue
					}
					key := name + "/" + mName
					if seen[key] {
						continue
					}
					seen[key] = true
					out = append(out, ui.CatalogItem{
						Provider: name,
						ID:       mName,
						Name:     mName,
						Favorite: fav[mName],
					})
				}
			}
			if orProviderName != "" {
				if models, err := loadCatalog(fctx); err == nil {
					matched := searchCatalog(models, query, p.Favorites, 300, freeOnly)
					for _, cm := range matched {
						key := orProviderName + "/" + cm.ID
						if seen[key] {
							continue
						}
						seen[key] = true
						out = append(out, ui.CatalogItem{
							Provider:        orProviderName,
							ID:              cm.ID,
							Name:            cm.Name,
							Context:         cm.Context,
							PromptPrice:     cm.Prompt,
							CompletionPrice: cm.Completion,
							Tools:           cm.Tools,
							Vision:          cm.Vision,
							Favorite:        fav[cm.ID],
							Free:            isFree(cm),
						})
					}
				}
			}
			return out, nil
		},
		FetchEndpoints: func(fctx context.Context, modelName string) ([]ui.RouteOption, error) {
			eps, err := fetchEndpoints(fctx, modelName)
			if err != nil {
				return nil, err
			}
			rankEndpoints(eps, profileOf(agent.Session()))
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
		},
		OnPrunerChanged: func(provider, model string) {
			if err := config.SavePruner(provider, model); err != nil {
				fmt.Fprintf(os.Stderr, "axon: could not save pruner: %v\n", err)
			}
		},
		OnExplorerChanged: func(provider, model string) {
			if err := config.SaveExplorer(provider, model); err != nil {
				fmt.Fprintf(os.Stderr, "axon: could not save explorer: %v\n", err)
			}
		},
		OnModelChanged: func(provider, model string) {
			curCfg.Provider = orProvider(provider, curCfg.Provider)
			curCfg.ModelName = model
			if err := config.SaveModel(curCfg.Provider, model); err != nil {
				fmt.Fprintf(os.Stderr, "axon: could not save model: %v\n", err)
			}
			p := loadModelPrefs()
			p.Provider = curCfg.Provider
			p.useRouteFor(model)
			_ = saveModelPrefs(p)
		},
		OnFavoriteChanged: func(model string, on bool) error {
			p := loadModelPrefs()
			p.setFavorite(model, on)
			return saveModelPrefs(p)
		},
		OnRouteChanged: func(route string) (axon.Settings, error) {
			p := loadModelPrefs()
			p.Provider = curCfg.Provider
			p.setRoute(curCfg.ModelName, route)
			if err := saveModelPrefs(p); err != nil {
				return curSettings, err
			}
			return rebuildModel(curSettings, curCfg.Provider, curCfg.ModelName)
		},
		OnOpenRouterOptsChanged: func(opts ui.OpenRouterOpts) (axon.Settings, error) {
			p := loadModelPrefs()
			next := curSettings
			if opts.ReasoningEffort != nil {
				p.ReasoningEffort = *opts.ReasoningEffort
				next.Model.ReasoningEffort = *opts.ReasoningEffort
			}
			if opts.ExcludeReasoning != nil {
				p.ExcludeReasoning = *opts.ExcludeReasoning
				next.Model.ExcludeReasoning = *opts.ExcludeReasoning
			}
			if opts.WebSearch != nil {
				p.WebSearch = *opts.WebSearch
				next.Model.WebSearch = *opts.WebSearch
			}
			if opts.Verbosity != nil {
				p.Verbosity = *opts.Verbosity
				next.Model.Verbosity = *opts.Verbosity
			}
			if opts.ClearTemp {
				p.Temperature = nil
				next.Model.Temperature = nil
			} else if opts.Temperature != nil {
				v := *opts.Temperature
				p.Temperature = &v
				next.Model.Temperature = &v
			}
			if opts.ProviderSort != nil {
				p.ProviderSort = *opts.ProviderSort
				next.Model.ProviderSort = *opts.ProviderSort
			}
			if opts.ProviderZDR != nil {
				p.ProviderZDR = *opts.ProviderZDR
				next.Model.ProviderZDR = *opts.ProviderZDR
			}
			if opts.MiddleOut != nil {
				p.MiddleOut = *opts.MiddleOut
				next.Model.MiddleOut = *opts.MiddleOut
			}
			if err := saveModelPrefs(p); err != nil {
				return curSettings, err
			}
			return rebuildModel(next, curCfg.Provider, curCfg.ModelName)
		},
		OnMentorChanged: func(on bool, site string, maximizer *bool) error {
			p := loadModelPrefs()
			v := on
			p.Mentor = &v
			if site != "" {
				p.MentorSite = site
			}
			if maximizer != nil {
				p.Maximizer = *maximizer
			}
			return saveModelPrefs(p)
		},
		OnBrowserChanged: func(on bool) error {
			p := loadModelPrefs()
			v := on
			p.Browser = &v
			return saveModelPrefs(p)
		},
		OnContextLimitChanged: func(tokens int) error {
			if err := config.SaveContextLimit(tokens); err != nil {
				return err
			}
			lim := tokens
			curSettings.Model.ContextLimit = &lim
			return nil
		},
		OnThemeChanged: func(theme string) error {
			p := loadModelPrefs()
			p.Theme = theme
			return saveModelPrefs(p)
		},
	})
}

// runWorker runs a headless agent that executes initialPrompt (if any) and
// stays connected to watchVoiceInbox so `axon voice` can send follow-ups,
// interrupt turns, and receive spoken answers back.
func runWorker(cfg config.Config, settings axon.Settings, model axon.Model, side sideModels, trace *ui.TraceLog, initialPrompt string, freshSession bool) (runErr error) {
	start := time.Now()
	ctx, stop := onceContext()
	defer stop()

	agent, err := newAgent(cfg, settings, model, side, trace.Emit, maxIterationsOnce)
	if err != nil {
		return err
	}
	if freshSession {
		agent.Reset()
	}
	stopLive, liveErr := goLive(settings, agent.SessionPath())
	defer func() {
		agent.Close()
		final := map[string][]byte{}
		if liveErr == nil && stopLive != nil {
			stopLive(final)
		}
		finishRun(cfg, settings, agent.SessionPath(), start, runErr, final)
	}()

	var busy atomic.Bool
	fromVoice := make(chan voice.Request, 4)
	go voice.WatchInbox(ctx, func() voice.Presence {
		cwd, _ := os.Getwd()
		return voice.Presence{
			PID:   os.Getpid(),
			Cwd:   cwd,
			Topic: sessionTopic(agent.SessionPath(), cwd),
			Busy:  busy.Load(),
		}
	}, fromVoice)

	// Requests come from this loop only. A new one stops the one before it and
	// waits until that has really ended: an agent takes one turn at a time.
	stopStep, stepDone := func() {}, make(chan struct{})
	close(stepDone)
	startStep := func(text, replyPath string) {
		if busy.Load() {
			stopStep()
			agent.Interrupt()
		}
		select {
		case <-stepDone:
		case <-ctx.Done():
			return
		}
		sctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		stopStep, stepDone = cancel, done
		busy.Store(true)
		go func() {
			defer close(done)
			defer busy.Store(false)
			defer cancel()
			res, stepErr := agent.Step(sctx, text)
			if replyPath != "" {
				out := res.Assistant
				if stepErr != nil {
					out = stepErr.Error()
				}
				_ = atomicfile.Write(replyPath, []byte(out), 0o600)
			}
		}()
	}

	if strings.TrimSpace(initialPrompt) != "" {
		startStep(initialPrompt, "")
	}

	idle := time.NewTimer(30 * time.Minute)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			agent.Interrupt()
			return nil
		case <-idle.C:
			if !busy.Load() {
				return nil
			}
			idle.Reset(30 * time.Minute)
		case req := <-fromVoice:
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(30 * time.Minute)
			startStep(req.Text, req.Reply)
		}
	}
}

// runUI is ui.Run; a variable so a test can drive the options without a terminal.
var runUI = ui.Run

// onceContext is the context a one-shot run stops on; a variable so a test
// can stand in for Ctrl-C.
var onceContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// runOnce drives a single turn with no TUI. Ctrl-C ends the process here,
// which is the ordinary expectation for a one-shot command.
func runOnce(cfg config.Config, settings axon.Settings, model axon.Model, side sideModels, trace *ui.TraceLog, prompt string) (runErr error) {
	start := time.Now()
	ctx, stop := onceContext()
	defer stop()

	renderer := ui.NewPlain(os.Stdout, os.Stderr)
	defer renderer.Close()

	agent, err := newAgent(cfg, settings, model, side, fanOut(renderer.Emit, trace.Emit), maxIterationsOnce)
	if err != nil {
		return err
	}
	stopLive, err := goLive(settings, agent.SessionPath())
	// A one-shot run has no one to tell "close it": it waits for the holder to
	// finish or go stale, saying so once, instead of exiting with nothing done.
	for waited := false; errors.Is(err, ErrSessionInUse) && ctx.Err() == nil; waited = true {
		if !waited {
			fmt.Fprintf(os.Stderr, "axon: %v; waiting for it\n", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		stopLive, err = goLive(settings, agent.SessionPath())
	}
	if err != nil {
		agent.Close()
		return err
	}
	defer func() {
		agent.Close()
		final := map[string][]byte{}
		stopLive(final)
		finishRun(cfg, settings, agent.SessionPath(), start, runErr, final)
	}()

	agent.StartFresh()
	if _, err := agent.Step(ctx, prompt); err != nil {
		if errors.Is(err, axon.ErrInterrupted) || errors.Is(err, context.Canceled) {
			return nil
		}

		return err
	}

	return nil
}

// fanOut combines event sinks into the single func axon.Config.OnEvent
// accepts. Every sink sees every event, in order, on the same goroutine —
// that goroutine is always the turn's own, so none of them may block.
func fanOut(sinks ...func(context.Context, axon.Event)) func(context.Context, axon.Event) {
	return func(ctx context.Context, e axon.Event) {
		for _, sink := range sinks {
			sink(ctx, e)
		}
	}
}

// maxIterationsOnce bounds how many model calls a single non-interactive run
// may make.
//
// Interactive sessions are deliberately unbounded: a human is watching and
// Ctrl-C ends a turn that has lost its way. -prompt has neither. Without a
// bound, a model that keeps calling tools and never answers spends the user's
// budget until something else kills the process, which is the failure mode
// axon.Config.MaxIterations exists to prevent and which every unattended
// embedder is told to guard against.
//
// The number is chosen to be far above any real task — traced runs of a
// multi-file feature settle around a dozen calls — so reaching it means the
// loop is stuck, not that the work was large. Counted browser goals ("apply
// to 20") legitimately need ~8 calls per item, so the default leaves room for
// them; AXON_MAX_ITERATIONS overrides it.
var maxIterationsOnce = maxIterationsFromEnv()

func maxIterationsFromEnv() int {
	for _, k := range []string{"AXON_MAX_ITERATIONS"} {
		var n int
		if _, err := fmt.Sscanf(os.Getenv(k), "%d", &n); err == nil && n > 0 {
			return n
		}
	}
	return 400
}

// newAgent constructs the runtime. Both modes go through here so they cannot
// drift into configuring the agent differently; what legitimately differs
// between them is passed in.
func newAgent(cfg config.Config, settings axon.Settings, model axon.Model, side sideModels, onEvent func(context.Context, axon.Event), maxIterations int) (*axon.Agent, error) {
	cfg.SystemPrompt += whereHint()
	// One id per agent: its Chrome tabs are owned and labelled by it, so two
	// agents in one folder never share brother, council or browser tabs.
	agentEnv := "AXON_AGENT_ID=" + browser.NewAgentTag()
	servers := make([]axon.MCPServer, 0, len(cfg.MCPServers)+1)
	for _, s := range cfg.MCPServers {
		servers = append(servers, axon.MCPServer{Command: s.Command, Args: s.Args, Env: s.Env, IsolateEnv: s.IsolateEnv})
	}
	prefs := loadModelPrefs()
	if !browser.HasConfiguredBrowserMCP(cfg.MCPServers) && browser.Enabled(prefs.Browser) {
		if srv := browser.PickServer(); srv != nil {
			servers = append(servers, axon.MCPServer{Command: srv.Command, Args: srv.Args, Env: append(srv.Env, agentEnv), IsolateEnv: srv.IsolateEnv})
			cfg.SystemPrompt += browser.Hint()
		}
	} else if browser.HasConfiguredBrowserMCP(cfg.MCPServers) {
		cfg.SystemPrompt += browser.SystemHint
	}
	// Brother is off unless AXON_BROTHER=1: the agent works alone and its
	// prompt never mentions brother; the bridge is a hook to plug back in.
	if !browser.HasConfiguredMentorMCP(cfg.MCPServers) && os.Getenv("AXON_BROTHER") == "1" {
		// Brother is attached whenever it is reachable; the council switch
		// only decides whether council comes with it.
		cwd, _ := os.Getwd()
		if mSrv := browser.DiscoverMentorServer(cwd); mSrv != nil {
			env := append(mSrv.Env, agentEnv)
			if mentorEnabled(prefs) {
				cfg.SystemPrompt += "\n\n" + config.TeamRules + browser.MentorSystemHint(prefs.Maximizer)
			} else {
				env = append(env, "AXON_COUNCIL=0")
				cfg.SystemPrompt += browser.BrotherOnlyHint
			}
			servers = append(servers, axon.MCPServer{Command: mSrv.Command, Args: mSrv.Args, Env: env, IsolateEnv: mSrv.IsolateEnv})
		}
	} else if browser.HasConfiguredMentorMCP(cfg.MCPServers) {
		cfg.SystemPrompt += "\n\n" + config.TeamRules + browser.MentorSystemHint(prefs.Maximizer)
	}

	return axon.New(axon.Config{
		Model:         model,
		SystemPrompt:  cfg.SystemPrompt,
		ResultNote:    modeResultNote,
		MCPServers:    servers,
		OnEvent:       onEvent,
		Settings:      settings,
		Pruner:        side.pruner,
		Explorers:     side.explorers,
		MaxIterations: maxIterations,
		// The same model that answers turns also names them. A title request
		// is one cheap, tool-free call on turn 1; a dedicated model is not
		// worth a second config knob. If the call fails, axon falls back to
		// the deterministic truncation, so this can never break a turn.
		TitleModel: model,
	})
}

// onboarding is what a first run with nothing configured prints.
const onboarding = `no model configured

Write ~/.config/axon/axon.yaml:

    provider: openrouter
    model: deepseek/deepseek-v3.2

A ./axon.yaml in the working directory overrides the user config, and
LLM_PROVIDER / LLM_MODEL override both.

Providers and credentials are configured in axon:

    See https://github.com/atakang7/axon#configuration`

// axonSetup tells the user how to set up axon when its config is missing.
const axonSetup = `axon needs axon configured first.

    mkdir -p ~/.config/axon
    # Copy axon.example.yaml from the axon repo to ~/.config/axon/axon.yaml
    printf 'OPENROUTER_API_KEY=sk-or-...\n' > ~/.config/axon/.env
    chmod 600 ~/.config/axon/.env

See https://github.com/atakang7/axon#configuration`

// whereHint tells the model where each tool runs. Every machine and Chrome is
// named by what it advertises itself: daemons by /status, Chromes by their hub.
func whereHint() string {
	host, _ := os.Hostname()
	wd, _ := os.Getwd()
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	var self axon.EnvStatus
	var others []axon.EnvStatus
	if e := axon.FindEnvs(ctx, wd); e != nil {
		if st, ok := e.Self(ctx); ok {
			self, host = st, st.Name
		}
		for _, st := range e.Discover(ctx) {
			if st.Name != self.Name {
				others = append(others, st)
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n\nWhere things run:\n- You are on %s (%s). Your folder is %s.\n- bash, file tools and screenshot run here. screenshot can open this machine's localhost.", host, runtime.GOOS, wd)
	if runtime.GOOS == "windows" {
		// The exec tool prefers Git Bash and falls back to PowerShell; telling
		// the model the wrong one made it write oracles that could not run.
		fmt.Fprintf(&b, "\n- Shell: %s. Use python, not python3.", axon.ShellName())
	}
	for _, st := range others {
		fmt.Fprintf(&b, "\n- Machine %q (%s) has %s. Its folder is %s. Run commands there with env_exec env=%q.", st.Name, st.OS, strings.Join(st.Has, ", "), st.Folder, st.Name)
		if st.Mount != "" {
			fmt.Fprintf(&b, " It sees this workspace at %s.", st.Mount)
		}
	}
	if len(others) > 0 {
		b.WriteString("\n- The workspace is shared: env_exec runs in the same project files there, and what it writes is here when it returns. Never copy project files between machines; env_put and env_fetch are only for files outside the workspace.")
	}
	b.WriteString(browser.ChromeLines(ctx, host))
	return b.String()
}

func checkDaemonUpdate(ctx context.Context) (string, bool) {
	path, err := executable()
	if err != nil || path == "" || held() {
		return "", false
	}
	msg, _ := performUpdate(ctx, updateOptions{
		APIURL:        releaseAPIURL(),
		CurrentVer:    version,
		ExePath:       path,
		StatePath:     defaultUpdateStatePath(),
		SkipModelTest: true,
	})
	return path, strings.HasPrefix(msg, updatedPrefix)
}

func mentorEnabled(prefs modelPrefs) bool { return browser.MentorEnabled(prefs.Mentor) }
