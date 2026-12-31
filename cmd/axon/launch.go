package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/coding/ui"
	_ "github.com/atakang7/axon/v2/plug/openrouter"
	axon "github.com/atakang7/axon/v2/runtime"
)

// options is the command line.
type options struct {
	config       string
	prompt       string
	worker       bool
	newSession   bool
	noReasoning  bool
	stdio        bool
	acp          bool
	contextLimit int
	mode         string
	version      bool
	help         bool
}

// parseOptions reads the command line and refuses combinations that make no
// sense.
func parseOptions() (options, error) {
	var o options
	flag.StringVar(&o.config, "config", "", "path to a config file, instead of the usual cascade")
	flag.StringVar(&o.prompt, "prompt", "", "run one prompt non-interactively and exit")
	flag.BoolVar(&o.worker, "worker", false, "run as a headless voice-managed worker (stays listening to voice inbox)")
	flag.BoolVar(&o.newSession, "new", false, "start a brand-new session instead of resuming the folder's latest session")
	flag.BoolVar(&o.noReasoning, "no-reasoning", false, "disable model reasoning tokens at the API level")
	flag.BoolVar(&o.stdio, "stdio", false, "run the axon UI JSON bridge")
	flag.BoolVar(&o.acp, "acp", false, "run as an ACP v1 agent over stdio")
	flag.IntVar(&o.contextLimit, "context-limit", -1, "input-token ceiling for one request; 0 means no limit (-1 leaves it to the config)")
	flag.BoolVar(&o.version, "version", false, "print the version and exit")
	flag.StringVar(&o.mode, "mode", "", "how the agent works: default, or agile (short structured thinking, fast actions); also AXON_MODE or \"mode\" in models.json")
	flag.Parse()

	switch word := flag.Arg(0); {
	case word == "version" && flag.NArg() == 1:
		o.version = true
	case word == "help" && flag.NArg() == 1:
		o.help = true
	case word != "":
		// Dropping it silently would start something the user did not ask for.
		return o, fmt.Errorf("unknown command %q; to run one prompt: axon -prompt \"...\"\n%s", word, commandList)
	}
	if o.version || o.help {
		return o, nil
	}
	if (o.acp && o.stdio) || (o.stdio && o.prompt != "") {
		return o, errors.New("choose only one of --stdio, --acp, --prompt")
	}
	if o.acp && o.prompt != "" {
		return o, errors.New("--acp and --prompt cannot be used together")
	}
	if o.contextLimit < -1 {
		return o, fmt.Errorf("-context-limit %d is not a size: use 0 for no limit, or a token count", o.contextLimit)
	}
	return o, nil
}

func printHelp() {
	fmt.Println(commandList)
	flag.CommandLine.SetOutput(os.Stdout)
	flag.PrintDefaults()
}

// launch is what every mode starts an agent from: the resolved configuration,
// the models built from it, and the trace they are recorded in.
type launch struct {
	cfg      config.Config
	settings axon.Settings
	model    axon.Model
	side     sideModels
	trace    *ui.TraceLog
}

// prepare resolves configuration, saved choices and the command line into a
// launch. The caller closes its trace.
func prepare(o options) (launch, error) {
	cfg, settings, err := resolveConfig(o)
	if err != nil {
		return launch{}, err
	}
	if settings.Meter, err = startMeter(settings); err != nil {
		return launch{}, err
	}
	model, err := settings.NewModel(cfg.Provider, cfg.ModelName, true)
	if err != nil {
		return launch{}, err
	}
	for _, w := range cfg.Warnings {
		fmt.Fprintf(os.Stderr, "axon: %s\n", w)
	}

	trace := openTrace()
	// Tapping the models here, at the one place they are resolved, is what
	// puts the actual prompts in the trace. The side models are tapped too:
	// what a checkpoint kept and what the explorer read are as worth auditing
	// as the agent's own requests.
	side, err := resolveSideModels(cfg, settings, trace)
	if err != nil {
		trace.Close()
		return launch{}, err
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
	return launch{cfg: cfg, settings: settings, model: trace.Wiretap("main", model), side: side, trace: trace}, nil
}

// openTrace starts the trace log: an unfiltered event sink alongside whichever
// renderer the mode picks. It never fails the run: a broken cache dir means no
// trace, not no axon.
func openTrace() *ui.TraceLog {
	trace, err := ui.NewTraceLog(ui.DefaultTracePath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "axon: trace log disabled: %v\n", err)
	}
	if path := trace.Path(); path != "" {
		fmt.Fprintf(os.Stderr, "axon: trace: %s\n", path)
	}
	return trace
}

// resolveConfig loads the agent's config (which provider and model) and the
// runtime's settings (where providers live, credentials, every knob), then
// lays the saved choices and the command line over them.
func resolveConfig(o options) (config.Config, axon.Settings, error) {
	cfg, err := config.Load(o.config)
	if err != nil {
		if errors.Is(err, config.ErrNoModel) {
			err = errors.New(onboarding)
		}
		return cfg, axon.Settings{}, err
	}
	settings, err := axon.Load()
	if err != nil {
		if errors.Is(err, axon.ErrMissingConfig) || errors.Is(err, axon.ErrMissingEnv) {
			err = fmt.Errorf("%w\n\n%s", err, axonSetup)
		}
		return cfg, settings, err
	}

	// The context limit is the one runtime knob axon's config and its
	// command line both carry, because it is the one people change to match a
	// model they just switched to. -context-limit wins over the agent's
	// config, which wins over the runtime's own model.context_limit.
	if limit := o.contextLimit; limit >= 0 {
		settings.Model.ContextLimit = &limit
	} else if cfg.ContextLimit != nil {
		limit := *cfg.ContextLimit
		settings.Model.ContextLimit = &limit
	}

	// A model picked in the editor overrides the config's, and the provider the
	// user chose for that model is applied.
	prefs := loadModelPrefs()
	if prefs.Model != "" {
		cfg.Provider = orProvider(prefs.Provider, cfg.Provider)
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
	prefs.overlay(&settings.Model)
	if o.noReasoning {
		settings.Model.ExcludeReasoning = true
		settings.Model.ReasoningEffort = "none"
	}
	// applyMode lowers the effort for agile mode unless one was already
	// chosen in the config or the editor.
	return cfg, settings, applyMode(&cfg, &settings, resolveMode(o.mode))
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
