package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/coding/ui"
	_ "github.com/atakang7/axon/v2/plug/clickhouse"
	_ "github.com/atakang7/axon/v2/plug/files"
	_ "github.com/atakang7/axon/v2/plug/openrouter"
	axon "github.com/atakang7/axon/v2/runtime"
)

// options is the command line.
type options struct {
	agent        string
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
	flag.StringVar(&o.agent, "agent", "", "path to an axon.yaml agent manifest")
	flag.StringVar(&o.config, "config", "", "path to an agent manifest or legacy config file")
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
// the agent manifest, the models built from it, and the trace they are
// recorded in.
type launch struct {
	cfg      config.Config
	settings axon.Settings
	manifest *axon.Manifest
	isCoder  bool
	model    axon.Model
	side     sideModels
	trace    *ui.TraceLog
	fresh    bool // the run starts a new session
}

// prepare resolves configuration, saved choices and the command line into a
// launch. The caller closes its trace.
func prepare(o options) (launch, error) {
	cfg, settings, manifest, isCoder, err := resolveConfig(o)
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
	return launch{cfg: cfg, settings: settings, manifest: manifest, isCoder: isCoder, model: trace.Wiretap("main", model), side: side, trace: trace}, nil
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

// loadLaunchManifest selects the agent manifest for this invocation:
// -agent path, else -config path (when it is an agent manifest), else ./axon.yaml
// in the working directory, else Coder's built-in coder/axon.yaml.
func loadLaunchManifest(o options) (manifest *axon.Manifest, isCoder bool, legacyConfigPath string, err error) {
	if o.agent != "" {
		m, err := axon.LoadManifest(o.agent)
		return m, false, "", err
	}
	if o.config != "" {
		data, err := os.ReadFile(o.config)
		if err != nil {
			return nil, false, "", err
		}
		if axon.IsAgentManifestBytes(data) {
			m, err := axon.LoadManifest(o.config)
			return m, false, "", err
		}
		m, err := axon.LoadManifestFS(config.CoderFS, "coder/axon.yaml")
		return m, true, o.config, err
	}
	if _, err := os.Stat("axon.yaml"); err == nil {
		m, err := axon.LoadManifest("axon.yaml")
		return m, false, "", err
	}
	m, err := axon.LoadManifestFS(config.CoderFS, "coder/axon.yaml")
	return m, true, "", err
}

// resolveConfig loads the agent manifest (axon.yaml) and user settings
// (settings.yaml, or legacy ~/.config/axon/axon.yaml), then lays saved choices
// and command-line flags over them.
func resolveConfig(o options) (config.Config, axon.Settings, *axon.Manifest, bool, error) {
	manifest, isCoder, legacyPath, err := loadLaunchManifest(o)
	if err != nil {
		return config.Config{}, axon.Settings{}, nil, false, err
	}

	settings, err := axon.Load()
	if err != nil {
		if errors.Is(err, axon.ErrMissingConfig) || errors.Is(err, axon.ErrMissingEnv) {
			err = fmt.Errorf("%w\n\n%s", err, axonSetup)
		}
		return config.Config{}, settings, nil, false, err
	}

	cfg, cfgErr := config.Load(legacyPath)
	manifestPinsModel := manifest.Model.Use != "" && manifest.Model.Model != ""
	if cfgErr != nil {
		if !manifestPinsModel {
			if errors.Is(cfgErr, config.ErrNoModel) {
				cfgErr = errors.New(onboarding)
			}
			return config.Config{}, axon.Settings{}, nil, false, cfgErr
		}
		cfg = config.Config{}
	}

	// Copy manifest identity, instructions, model, and side roles into cfg.
	cfg.Name = manifest.Name
	cfg.Source = manifest.Source
	if isCoder {
		// Preserve an explicit custom system_prompt from legacy user settings
		// when running Coder; otherwise Coder's coder.md from its manifest wins.
		if cfg.SystemPrompt == "" || cfg.SystemPrompt == config.DefaultSystemPrompt {
			cfg.SystemPrompt = manifest.Instructions
		} else {
			manifest.Instructions = cfg.SystemPrompt
		}
	} else {
		cfg.SystemPrompt = manifest.Instructions
		if manifest.Model.Use != "" {
			cfg.Provider = manifest.Model.Use
		}
		if manifest.Model.Model != "" {
			cfg.ModelName = manifest.Model.Model
		}
		if p := strings.TrimSpace(os.Getenv("LLM_PROVIDER")); p != "" {
			cfg.Provider = p
		}
		if m := strings.TrimSpace(os.Getenv("LLM_MODEL")); m != "" {
			cfg.ModelName = m
		}
		if manifest.Pruner != nil {
			cfg.Pruner = config.PrunerRef{Provider: manifest.Pruner.Provider, Model: manifest.Pruner.Model}
		}
		if manifest.Explorer != nil {
			cfg.Explorer = config.ExplorerRef{Provider: manifest.Explorer.Provider, Model: manifest.Explorer.Model, Models: manifest.Explorer.Models}
		}
	}

	// Validate the manifest's tools, model plug, plug buttons, and storage
	// plugs up front so unknown fields/tools/plugs fail fast with line numbers.
	if err := axon.ValidateManifest(manifest, axon.ManifestOptions{
		Settings:    settings,
		ToolBundles: map[string][]axon.Tool{"devices": nil},
	}); err != nil {
		return config.Config{}, axon.Settings{}, nil, false, err
	}

	// Apply manifest model options onto settings before CLI overrides.
	if len(manifest.Model.Options) > 0 {
		if settings.Model.Options == nil {
			settings.Model.Options = map[string]any{}
		}
		for k, v := range manifest.Model.Options {
			settings.Model.Options[k] = v
		}
	}
	if manifest.Model.MaxTokens > 0 {
		settings.Model.MaxTokens = manifest.Model.MaxTokens
	}
	if manifest.Model.RequestTimeout > 0 {
		settings.Model.RequestTimeout = manifest.Model.RequestTimeout
	}
	if manifest.Model.IdleTimeout > 0 {
		settings.Model.IdleTimeout = manifest.Model.IdleTimeout
	}
	if manifest.Model.ReasoningEffort != "" {
		settings.Model.ReasoningEffort = manifest.Model.ReasoningEffort
	}
	if manifest.Model.ExcludeReasoning {
		settings.Model.ExcludeReasoning = true
	}
	if manifest.Model.Temperature != nil {
		v := *manifest.Model.Temperature
		settings.Model.Temperature = &v
	}
	if manifest.Model.Route != "" && cfg.Provider != "" && cfg.ModelName != "" {
		settings = settings.WithRoute(cfg.Provider, cfg.ModelName, manifest.Model.Route)
	}

	// The context limit is the one runtime knob axon's config and its
	// command line both carry, because it is the one people change to match a
	// model they just switched to. -context-limit wins over manifest, which
	// wins over legacy config, which wins over runtime model.context_limit.
	if limit := o.contextLimit; limit >= 0 {
		settings.Model.ContextLimit = &limit
	} else if manifest.Model.ContextLimit != nil {
		limit := *manifest.Model.ContextLimit
		settings.Model.ContextLimit = &limit
	} else if cfg.ContextLimit != nil {
		limit := *cfg.ContextLimit
		settings.Model.ContextLimit = &limit
	}

	// Saved UI model preferences apply when the manifest did not pin its own
	// model (e.g. Coder's axon.yaml lets the user switch models in the UI).
	prefs := loadModelPrefs()
	if !manifestPinsModel {
		if prefs.Model != "" {
			cfg.Provider = orProvider(prefs.Provider, cfg.Provider)
			cfg.ModelName = prefs.Model
		}
	}
	// AXON_MODEL pins a model for one run over saved UI prefs.
	if m := strings.TrimSpace(os.Getenv("AXON_MODEL")); m != "" {
		cfg.ModelName = m
		prefs.Route = ""
	}
	if !manifestPinsModel {
		if route := resolveRoute(settings, cfg.Provider, cfg.ModelName, prefs); route != "" {
			settings = settings.WithRoute(cfg.Provider, cfg.ModelName, route)
		}
		prefs.overlay(&settings.Model)
	}
	if o.noReasoning {
		settings.Model.ExcludeReasoning = true
		settings.Model.ReasoningEffort = "none"
	}
	if isCoder {
		if err := applyMode(&cfg, &settings, resolveMode(o.mode)); err != nil {
			return cfg, settings, manifest, isCoder, err
		}
		manifest.Instructions = cfg.SystemPrompt
	} else {
		modeResultNote = ""
	}
	return cfg, settings, manifest, isCoder, nil
}

// onboarding is what a first run with nothing configured prints.
const onboarding = `no model configured

Write ~/.config/axon/settings.yaml:

    provider: openrouter
    model: deepseek/deepseek-v3.2

Or put an agent manifest in ./axon.yaml (or pass -agent path/to/axon.yaml).
LLM_PROVIDER / LLM_MODEL override the model selection.

Providers and credentials are configured in axon:

    See https://github.com/atakang7/axon#configuration`

// axonSetup tells the user how to set up axon when its config is missing.
const axonSetup = `axon needs axon configured first.

    mkdir -p ~/.config/axon
    # Copy settings.example.yaml from the axon repo to ~/.config/axon/settings.yaml
    printf 'OPENROUTER_API_KEY=sk-or-...\n' > ~/.config/axon/.env
    chmod 600 ~/.config/axon/.env

See https://github.com/atakang7/axon#configuration`
