package host

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/coder/config"
	_ "github.com/atakang7/axon/v2/plug/clickhouse"
	_ "github.com/atakang7/axon/v2/plug/files"
	_ "github.com/atakang7/axon/v2/plug/openrouter"
	axon "github.com/atakang7/axon/v2/runtime"
)

// Version is this build.
var Version = piece.Version

// Options is what the person starting Coder chose for this run.
type Options struct {
	Agent        string // path to an axon.yaml
	Config       string // the same, or a settings file from before axon.yaml
	Mode         string
	NoReasoning  bool
	ContextLimit *int   // nil leaves it to the configuration
	Session      string // a name to keep the session under, apart from everyone else's
}

// Launch is what every mode starts an agent from: the resolved configuration,
// the agent manifest and the models built from it.
type Launch struct {
	Cfg      config.Config
	Settings axon.Settings
	Manifest *axon.Manifest
	IsCoder  bool
	Model    axon.Model
	Side     SideModels
	Fresh    bool // the run starts a new session

	Cwd   string              // the folder to work in, "" for the process's own
	Watch func(axon.Activity) // also told what the agent is doing
}

// Prepare resolves configuration, saved choices and the command line into a
// launch.
func Prepare(o Options) (Launch, error) {
	cfg, settings, manifest, isCoder, err := resolveConfig(o)
	if err != nil {
		return Launch{}, err
	}
	if settings.Meter, err = startMeter(settings); err != nil {
		return Launch{}, err
	}
	model, err := settings.NewModel(cfg.Provider, cfg.ModelName, true)
	if err != nil {
		return Launch{}, err
	}
	for _, w := range cfg.Warnings {
		fmt.Fprintf(os.Stderr, "axon: %s\n", w)
	}

	side, err := resolveSideModels(cfg, settings)
	if err != nil {
		return Launch{}, err
	}
	return Launch{Cfg: cfg, Settings: settings, Manifest: manifest, IsCoder: isCoder, Model: model, Side: side}, nil
}

// LoadLaunchManifest selects the agent manifest for this invocation:
// -agent path, else -config path (when it is an agent manifest), else ./axon.yaml
// in the working directory, else Coder's built-in coder/axon.yaml.
func LoadLaunchManifest(o Options) (manifest *axon.Manifest, isCoder bool, legacyConfigPath string, err error) {
	if o.Agent != "" {
		m, err := axon.LoadManifest(o.Agent)
		return m, false, "", err
	}
	if o.Config != "" {
		data, err := os.ReadFile(o.Config)
		if err != nil {
			return nil, false, "", err
		}
		if axon.IsAgentManifestBytes(data) {
			m, err := axon.LoadManifest(o.Config)
			return m, false, "", err
		}
		m, err := axon.LoadManifestFS(config.CoderFS, "coder/axon.yaml")
		return m, true, o.Config, err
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
func resolveConfig(o Options) (config.Config, axon.Settings, *axon.Manifest, bool, error) {
	manifest, isCoder, legacyPath, err := LoadLaunchManifest(o)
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
	if o.ContextLimit != nil {
		limit := *o.ContextLimit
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
	prefs := LoadModelPrefs()
	if !manifestPinsModel {
		if prefs.Model != "" {
			cfg.Provider = OrProvider(prefs.Provider, cfg.Provider)
			cfg.ModelName = prefs.Model
		}
	}
	// AXON_MODEL pins a model for one run over saved UI prefs.
	if m := strings.TrimSpace(os.Getenv("AXON_MODEL")); m != "" {
		cfg.ModelName = m
		prefs.Route = ""
	}
	if !manifestPinsModel {
		if route := ResolveRoute(settings, cfg.Provider, cfg.ModelName, prefs); route != "" {
			settings = settings.WithPickedRoute(cfg.Provider, cfg.ModelName, route)
		}
		prefs.overlay(&settings.Model)
	}
	if name := filepath.Base(o.Session); o.Session != "" {
		settings.Session.DataDir = filepath.Join(axon.DataDir(settings), "workers", name)
		settings.Session.Path = ""
		// The environment outranks the settings, so it has to agree.
		for k, v := range map[string]string{"AXON_DATA_DIR": settings.Session.DataDir, "AXON_SESSION_PATH": ""} {
			if os.Getenv(k) != "" {
				if err := os.Setenv(k, v); err != nil {
					return cfg, settings, manifest, isCoder, err
				}
			}
		}
	}
	if o.NoReasoning {
		settings.Model.ExcludeReasoning = true
		settings.Model.ReasoningEffort = "none"
	}
	if sb := manifest.Sandbox; sb != nil && !sb.Outside {
		if !sb.InternetAllowed() {
			// The provider searches the web on its own side, past every wall here.
			options := maps.Clone(settings.Model.Options)
			if options == nil {
				options = map[string]any{}
			}
			options["web_search"] = false
			settings.Model.Options = options
		}
		if sb.Time > 0 {
			settings.Tools.Exec.MaxTimeout = sb.Time
		}
	}
	if isCoder {
		if err := applyMode(&cfg, &settings, resolveMode(o.Mode)); err != nil {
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
