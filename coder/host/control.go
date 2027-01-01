package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/atakang7/axon/v2/coder/browser"
	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/runner"
	devicetools "github.com/atakang7/axon/v2/daemon/tools"
	axon "github.com/atakang7/axon/v2/runtime"
)

// controlAgentHandle adapts a live in-process *axon.Agent to control.WorkerHandle
// so EnvDaemon's ControlPlane (/v1/agents, SSE) owns the full lifecycle,
// real-time tool progress, instant steering/interrupts, and clean shutdown.
type controlAgentHandle struct {
	agent      *axon.Agent
	mu         sync.Mutex
	stepCancel context.CancelFunc
	onTool     func(string)
}

func (h *controlAgentHandle) PID() int { return os.Getpid() }

func (h *controlAgentHandle) Step(ctx context.Context, prompt string, onTool func(name string)) (string, error) {
	sctx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	h.stepCancel = cancel
	h.onTool = onTool
	h.mu.Unlock()
	defer func() {
		cancel()
		h.mu.Lock()
		h.stepCancel = nil
		h.onTool = nil
		h.mu.Unlock()
	}()
	res, err := h.agent.Step(sctx, prompt)
	if errors.Is(err, axon.ErrInterrupted) || errors.Is(err, context.Canceled) {
		return "", context.Canceled
	}
	return res.Assistant, err
}

func (h *controlAgentHandle) Interrupt() bool {
	h.mu.Lock()
	c := h.stepCancel
	h.mu.Unlock()
	if c != nil {
		c()
	}
	return h.agent.Interrupt() || c != nil
}

func (h *controlAgentHandle) Configure(patch control.ConfigPatch) error {
	if patch.ContextLimit != nil {
		h.agent.SetContextLimit(*patch.ContextLimit)
	}
	return nil
}

func (h *controlAgentHandle) Close() error { return h.agent.Close() }

func (h *controlAgentHandle) handleEvent(_ context.Context, e axon.Event) {
	h.mu.Lock()
	fn := h.onTool
	h.mu.Unlock()
	if fn == nil {
		return
	}
	switch e.Kind {
	case axon.KindToolCall:
		if e.Tool != nil {
			fn(e.Tool.Name)
		}
	case axon.KindToolResult, axon.KindToolError, axon.KindTurnEnd:
		fn("")
	}
}

// NewControlWorkerFactory returns a control.WorkerFactory that spawns real,
// full-tool *axon.Agent workers inside EnvDaemon with isolated per-worker
// session storage so multiple agents in the same folder never collide.
func NewControlWorkerFactory(baseFolder string) control.WorkerFactory {
	return func(_ context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
		cfg, settings, prefs, err := controlWorkerSettings(spec, sessionID)
		if err != nil {
			return nil, err
		}
		model, err := settings.NewModel(cfg.Provider, cfg.ModelName, true)
		if err != nil {
			return nil, err
		}
		side, err := resolveSideModels(cfg, settings)
		if err != nil {
			return nil, err
		}

		dir := runner.WorkDir(baseFolder, spec)
		h := &controlAgentHandle{}

		manifest, err := axon.LoadManifestFS(config.CoderFS, "coder/axon.yaml")
		if err != nil {
			return nil, err
		}
		if cfg.SystemPrompt != "" {
			manifest.Instructions = cfg.SystemPrompt
		}
		var envs *client.Envs
		if manifest.HasTool("devices") {
			envs = discoverEnvs(dir)
		}

		manifest.Instructions += whereHint(dir, envs, manifest) + fmt.Sprintf(
			"\n\n[WorkCard Protocol] When you finish a milestone, have a screenshot/preview URL to show, or need a decision from the user, POST a WorkCard to http://%s/v1/cards as JSON: {\"agent_id\":%q,\"project\":%q,\"kind\":\"review|decision|done|error\",\"headline\":\"...\",\"summary\":\"...\",\"artifacts\":[{\"type\":\"image|url|file\",\"path\":\"...\",\"href\":\"...\",\"caption\":\"...\"}],\"question\":\"...\"}. It reaches the user at once, through Voice and their editor.",
			client.LocalAddr(), spec.Name, spec.Project,
		)

		servers, hint := controlWorkerServers(cfg, prefs)
		manifest.Instructions += hint

		ag, err := axon.NewFromManifest(manifest, axon.ManifestOptions{
			Model:         model,
			ResultNote:    modeResultNote,
			Cwd:           dir,
			ToolBundles:   map[string][]axon.Tool{"devices": devicetools.Tools(envs)},
			MCPServers:    servers,
			OnEvent:       h.handleEvent,
			OnActivity:    Announce(),
			Settings:      withRecords(settings),
			Pruner:        side.pruner,
			Explorers:     side.explorers,
			MaxIterations: MaxIterationsOnce,
			TitleModel:    model,
		})
		if err != nil {
			return nil, err
		}
		h.agent = ag
		return h, nil
	}
}

// controlWorkerSettings is the saved config and settings with the user's model
// choice, then the spec's overrides, and a session folder of the worker's own.
func controlWorkerSettings(spec control.SpawnSpec, sessionID string) (cfg config.Config, settings axon.Settings, prefs ModelPrefs, err error) {
	cfg, err = config.Load("")
	if err != nil {
		return cfg, settings, prefs, fmt.Errorf("load config: %w", err)
	}
	settings, err = axon.Load()
	if err != nil {
		return cfg, settings, prefs, fmt.Errorf("load settings: %w", err)
	}

	prefs = LoadModelPrefs()
	if prefs.Model != "" {
		if prefs.Provider != "" {
			cfg.Provider = prefs.Provider
		}
		cfg.ModelName = prefs.Model
	}
	if m := control.NormalizeModel(spec.Model); m != "" {
		cfg.ModelName = m
		prefs.Route = ""
	}
	if route := ResolveRoute(settings, cfg.Provider, cfg.ModelName, prefs); route != "" {
		settings = settings.WithRoute(cfg.Provider, cfg.ModelName, route)
	}
	if prefs.ReasoningEffort != "" {
		settings.Model.ReasoningEffort = prefs.ReasoningEffort
	}
	if spec.NoReasoning {
		settings.Model.ExcludeReasoning = true
		settings.Model.ReasoningEffort = "none"
	}
	if spec.ContextLimit > 0 {
		lim := spec.ContextLimit
		settings.Model.ContextLimit = &lim
	}
	mode := resolveMode(spec.Mode)
	if err := applyMode(&cfg, &settings, mode); err != nil {
		return cfg, settings, prefs, err
	}

	// Isolate each worker's session files so parallel workers never collide.
	baseData := settings.Session.DataDir
	if baseData == "" {
		if home, herr := os.UserHomeDir(); herr == nil {
			baseData = filepath.Join(home, ".config", "axon")
		}
	}
	if baseData != "" {
		settings.Session.DataDir = filepath.Join(baseData, "workers", sessionID)
	}
	return cfg, settings, prefs, nil
}

// controlWorkerServers lists the MCP servers a worker gets, plus the prompt
// hint for the browser when it has one.
func controlWorkerServers(cfg config.Config, prefs ModelPrefs) (servers []axon.MCPServer, hint string) {
	agentEnv := "AXON_AGENT_ID=" + browser.NewAgentTag()
	servers = make([]axon.MCPServer, 0, len(cfg.MCPServers)+1)
	for _, s := range cfg.MCPServers {
		servers = append(servers, axon.MCPServer{Command: s.Command, Args: s.Args, Env: s.Env, IsolateEnv: s.IsolateEnv})
	}
	if !browser.HasConfiguredBrowserMCP(cfg.MCPServers) && browser.Enabled(prefs.Browser) {
		if srv := browser.PickServer(); srv != nil {
			servers = append(servers, axon.MCPServer{Command: srv.Command, Args: srv.Args, Env: append(srv.Env, agentEnv), IsolateEnv: srv.IsolateEnv})
			hint = browser.Hint()
		}
	} else if browser.HasConfiguredBrowserMCP(cfg.MCPServers) {
		hint = browser.SystemHint
	}
	return servers, hint
}
