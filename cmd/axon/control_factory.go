package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/config"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/runner"
)

// controlAgentHandle adapts a live in-process *axon.Agent to control.WorkerHandle
// so EnvDaemon's ControlPlane (/v1/agents, /board, SSE) owns the full lifecycle,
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

// newControlWorkerFactory returns a control.WorkerFactory that spawns real,
// full-tool *axon.Agent workers inside EnvDaemon with isolated per-worker
// session storage so multiple agents in the same folder never collide. tools
// gives each one what it can do besides coding.
func newControlWorkerFactory(baseFolder string, tools func(control.SpawnSpec) []axon.Tool) control.WorkerFactory {
	return func(_ context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
		cfg, err := config.Load("")
		if err != nil {
			return nil, fmt.Errorf("load config: %w", err)
		}
		settings, err := axon.Load()
		if err != nil {
			return nil, fmt.Errorf("load settings: %w", err)
		}

		prefs := loadModelPrefs()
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
		if route := resolveRoute(settings, cfg.Provider, cfg.ModelName, prefs); route != "" {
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
			return nil, err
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

		model, err := settings.NewFreeFirstClient(cfg.Provider, cfg.ModelName)
		if err != nil {
			return nil, err
		}
		side, err := resolveSideModels(cfg, settings, nil)
		if err != nil {
			return nil, err
		}

		dir := runner.WorkDir(baseFolder, spec)
		h := &controlAgentHandle{}

		cfg.SystemPrompt += whereHint() + fmt.Sprintf(
			"\n\n[WorkCard Protocol] When you finish a milestone, have a screenshot/preview URL to show, or need a decision from the user, POST a WorkCard to http://%s/v1/cards as JSON: {\"agent_id\":%q,\"project\":%q,\"kind\":\"review|decision|done|error\",\"headline\":\"...\",\"summary\":\"...\",\"artifacts\":[{\"type\":\"image|url|file\",\"path\":\"...\",\"href\":\"...\",\"caption\":\"...\"}],\"question\":\"...\"}. It immediately appears on the user's live /board and notifies Voice.",
			axon.LocalEnvAddr(), spec.Name, spec.Project,
		)

		agentEnv := "AXON_AGENT_ID=" + newAgentTag()
		servers := make([]axon.MCPServer, 0, len(cfg.MCPServers)+1)
		for _, s := range cfg.MCPServers {
			servers = append(servers, axon.MCPServer{Command: s.Command, Args: s.Args, Env: s.Env, IsolateEnv: s.IsolateEnv})
		}
		if !hasConfiguredBrowserMCP(cfg.MCPServers) && browserEnabled(prefs) {
			if srv := pickBrowserServer(); srv != nil {
				servers = append(servers, axon.MCPServer{Command: srv.Command, Args: srv.Args, Env: append(srv.Env, agentEnv), IsolateEnv: srv.IsolateEnv})
				cfg.SystemPrompt += browserHint()
			}
		} else if hasConfiguredBrowserMCP(cfg.MCPServers) {
			cfg.SystemPrompt += browserSystemHint
		}

		ag, err := axon.New(axon.Config{
			Model:         model,
			SystemPrompt:  cfg.SystemPrompt,
			ResultNote:    modeResultNote,
			Cwd:           dir,
			MCPServers:    servers,
			Tools:         tools(spec),
			OnEvent:       h.handleEvent,
			Settings:      settings,
			Pruner:        side.pruner,
			Explorers:     side.explorers,
			MaxIterations: maxIterationsOnce,
			TitleModel:    model,
		})
		if err != nil {
			return nil, err
		}
		h.agent = ag
		return h, nil
	}
}
