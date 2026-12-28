package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/config"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/daemon"
	"github.com/atakang7/axon/v2/internal/runner"
)

// controlAgentHandle adapts a live in-process *axon.Agent to control.WorkerHandle
// so the daemon's ControlPlane (/v1/agents, /board, SSE) owns the full lifecycle,
// real-time tool progress, instant steering/interrupts, and clean shutdown.
type controlAgentHandle struct {
	base, session string
	source        string // where its model comes from
	stale         bool   // what it was opened with is refused; only Step uses it

	mu     sync.Mutex
	agent  *axon.Agent
	spec   control.SpawnSpec
	look   bool
	onTool func(string)
	cost   float64 // of the last turn
}

// LastCost is what the last turn cost, in US dollars.
func (h *controlAgentHandle) LastCost() float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cost
}

func (h *controlAgentHandle) PID() int { return os.Getpid() }

func (h *controlAgentHandle) Step(ctx context.Context, prompt string, onTool func(name string)) (string, error) {
	h.mu.Lock()
	h.onTool, h.cost = onTool, 0
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.onTool = nil
		h.mu.Unlock()
	}()
	if h.stale {
		if err := h.reopen(); err != nil {
			return "", err
		}
	}
	res, err := h.now().Step(ctx, prompt)
	if errors.Is(err, axon.ErrInterrupted) || errors.Is(err, context.Canceled) {
		return "", context.Canceled
	}
	err = unpaid(h.source, err)
	h.stale = errors.Is(err, control.ErrSignedOut)
	return res.Assistant, err
}

func (h *controlAgentHandle) now() *axon.Agent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.agent
}

// reopen goes on with the same conversation, with the key of now: an agent
// keeps the one it was opened with.
func (h *controlAgentHandle) reopen() error {
	h.mu.Lock()
	spec := h.spec
	h.mu.Unlock()
	fresh, err := openControlAgent(h.base, spec, h.session, h.handleEvent)
	if err != nil {
		return err
	}
	f := fresh.(*controlAgentHandle)
	h.mu.Lock()
	old := h.agent
	h.agent, h.source, h.stale = f.agent, f.source, false
	h.agent.LookOnly(h.look)
	h.mu.Unlock()
	return old.Close()
}

// unpaid says what the user can do about a model that is refused for its key or
// its credit. Any other error stays as it is.
func unpaid(source string, err error) error {
	var api *axon.APIError
	if !errors.As(err, &api) {
		return err
	}
	name := source
	if source == "openrouter" {
		name = "OpenRouter"
	}
	switch api.Status {
	case http.StatusPaymentRequired:
		return userMust("The credit at " + name + " has run out. Add some there")
	case http.StatusUnauthorized:
		if source == "openrouter" {
			return userMust("OpenRouter doesn't accept Axon's key any more. Run axon setup on this computer to give it a new one")
		}
		return userMust(name + " doesn't accept Axon's key any more. Put a new one in " + axon.EnvPath())
	}
	return err
}

// userMust is what only the user can put right, said as what to do.
type userMust string

func (u userMust) Error() string        { return string(u) }
func (u userMust) Is(target error) bool { return target == control.ErrSignedOut }

// tryout only finds out whether the model answers.
type tryout struct {
	model  axon.Model
	source string
}

func (t tryout) Step(ctx context.Context, prompt string, _ func(string)) (string, error) {
	m, err := t.model.Complete(ctx, axon.Request{Messages: []axon.Msg{{Role: "user", Content: prompt}}})
	if err != nil {
		return "", unpaid(t.source, err)
	}
	return m.Content, nil
}
func (tryout) Configure(control.ConfigPatch) error { return nil }
func (tryout) PID() int                            { return os.Getpid() }
func (tryout) Close() error                        { return nil }

func (h *controlAgentHandle) Configure(patch control.ConfigPatch) error {
	if patch.ContextLimit != nil {
		h.mu.Lock()
		h.spec.ContextLimit = *patch.ContextLimit
		h.mu.Unlock()
		h.now().SetContextLimit(*patch.ContextLimit)
	}
	return nil
}

func (h *controlAgentHandle) Look(only bool) {
	h.mu.Lock()
	h.look = only
	h.mu.Unlock()
	h.now().LookOnly(only)
}

func (h *controlAgentHandle) Close() error { return h.now().Close() }

func (h *controlAgentHandle) handleEvent(_ context.Context, e axon.Event) {
	h.mu.Lock()
	if e.Kind == axon.KindUsage && e.Usage != nil {
		h.cost += e.Usage.Cost
	}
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
// full-tool *axon.Agent workers inside the daemon with isolated per-worker
// session storage so multiple agents in the same folder never collide.
func newControlWorkerFactory(baseFolder string) control.WorkerFactory {
	return func(_ context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
		return openControlAgent(baseFolder, spec, sessionID, nil)
	}
}

// openControlAgent opens the agent of a session with the settings and the key
// of now. With events nil, its own handle hears what it does.
func openControlAgent(baseFolder string, spec control.SpawnSpec, sessionID string, events func(context.Context, axon.Event)) (control.WorkerHandle, error) {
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

	if spec.Try {
		model, err := settings.NewClient(cfg.Provider, cfg.ModelName)
		if err != nil {
			return nil, err
		}
		return tryout{model: model, source: cfg.Provider}, nil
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

	dir, err := runner.WorkDir(baseFolder, spec)
	if err != nil {
		return nil, err
	}
	h := &controlAgentHandle{base: baseFolder, spec: spec, session: sessionID, source: cfg.Provider}
	if events == nil {
		events = h.handleEvent
	}

	cfg.SystemPrompt += whereHint() + fmt.Sprintf(
		"\n\n[WorkCard Protocol] When you finish a milestone, have a screenshot/preview URL to show, or need a decision from the user, POST a WorkCard to http://%s/v1/cards as JSON: {\"agent_id\":%q,\"project\":%q,\"kind\":\"review|decision|done|error\",\"headline\":\"...\",\"summary\":\"...\",\"artifacts\":[{\"type\":\"image|url|file\",\"path\":\"...\",\"href\":\"...\",\"caption\":\"...\"}],\"question\":\"...\"}. It immediately appears on the user's live /board and notifies Voice.",
		daemon.LocalAddr(), spec.Name, spec.Project,
	)

	agentEnv := "AXON_AGENT_ID=" + newAgentTag()
	servers := make([]axon.MCPServer, 0, len(cfg.MCPServers)+1)
	for _, s := range cfg.MCPServers {
		servers = append(servers, axon.MCPServer{Command: s.Command, Args: s.Args, Env: s.Env, IsolateEnv: s.IsolateEnv, Optional: true})
	}
	if !hasConfiguredBrowserMCP(cfg.MCPServers) && browserEnabled(prefs) {
		if srv := pickBrowserServer(); srv != nil {
			servers = append(servers, axon.MCPServer{Command: srv.Command, Args: srv.Args, Env: append(srv.Env, agentEnv), IsolateEnv: srv.IsolateEnv, Optional: true})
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
		OnEvent:       events,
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
