package axon

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// New constructs an Agent. Listed means allowed: only tools enabled via
// cfg.Builtins and cfg.Tools (plus cfg.MCPServers) are exposed to the model.
func New(cfg Config) (*Agent, error) {
	if cfg.Model == nil {
		return nil, ErrNoModel
	}
	if cfg.SystemPrompt == "" {
		return nil, ErrNoSystemPrompt
	}

	// Defaults are applied once, here, and the result is what every part of
	// this agent uses from now on. Nothing below re-reads configuration, so an
	// agent's behaviour is fixed at construction and two agents in one process
	// can differ.
	settings := cfg.Settings.WithDefaults()

	sess := cfg.Session
	if sess == nil {
		sess = NewMemorySession()
	}
	if cfg.Runner != nil {
		sess.runner = cfg.Runner
	}
	if cfg.Cwd != "" {
		if err := sess.SetCwd(cfg.Cwd); err != nil {
			return nil, fmt.Errorf("agent: set cwd: %w", err)
		}
	}

	shells := NewBackgroundShellsAt(settings.Session.BackgroundLogDir(os.Getpid()))
	limits := settings.Tools.limits()

	mcpClients, found, err := startToolSources(cfg.Runner, cfg.MCPServers)
	if err != nil {
		return nil, err
	}
	cfg.Tools = append(cfg.Tools, found...)

	tracer := newTracer(cfg, settings, sess)
	a := &Agent{
		tracer:        tracer,
		memory:        memoryTrack{project: filepath.Base(sess.Cwd)},
		model:         tracer.model(roleMain, cfg.Model),
		session:       sess,
		shells:        shells,
		limits:        limits,
		prunerModel:   tracer.model(rolePruner, cfg.Pruner),
		onEvent:       cfg.OnEvent,
		onActivity:    cfg.OnActivity,
		systemPrompt:  cfg.SystemPrompt,
		builtins:      append([]string(nil), cfg.Builtins...),
		nudges:        append([]Nudge(nil), cfg.Nudges...),
		mcpClients:    mcpClients,
		settings:      settings,
		titleModel:    tracer.model(roleTitle, cfg.TitleModel),
		maxIterations: cfg.MaxIterations,
		resultNote:    cfg.ResultNote,
		approve:       cfg.Approve,
	}
	for _, m := range append([]Model{cfg.Explorer}, cfg.Explorers...) {
		if m != nil {
			a.explorers = append(a.explorers, tracer.model(roleExplorer, m))
		}
	}
	if err := a.openMemory(); err != nil {
		closeMCP(mcpClients)
		return nil, err
	}
	own, err := a.ownTools()
	if err != nil {
		closeMCP(mcpClients)
		return nil, err
	}
	toolset, err := addTools(own, cfg.Tools)
	if err != nil {
		closeMCP(mcpClients)
		return nil, err
	}
	a.customTools = cfg.Tools
	a.setTools(toolset)

	if len(sess.Messages) == 0 {
		// The system prompt plus the workspace brief (root, files, build
		// commands, project instructions). Without the brief a model has to
		// guess where it is working; a small one guesses wrong.
		a.initSessionMessages()
	}

	// Model and Provider are left blank: Model is an interface an embedder can
	// implement with anything, so the runtime has no generic way to ask one
	// what it is. The embedder already knows — axon, for instance, names it
	// in its own config — and can log that alongside this event itself.
	a.emit(context.Background(), Event{Kind: KindSessionStart, Session: &SessionInfo{
		ID:       sess.ID,
		Cwd:      sess.Cwd,
		Path:     sess.Path(),
		PrunerOn: true,
	}})
	a.tellSessionNotice()

	a.noteActivity()

	return a, nil
}

// startToolSources starts the configured MCP servers in parallel and returns
// the tools they offer. When a server fails, those that started are closed.
func startToolSources(r CommandRunner, servers []MCPServer) ([]*mcpClient, []Tool, error) {
	type started struct {
		client *mcpClient
		tools  []Tool
		err    error
	}
	starts := make([]started, len(servers))
	var wg sync.WaitGroup
	for i, server := range servers {
		wg.Go(func() {
			c, t, err := startMCP(r, server)
			starts[i] = started{c, t, err}
		})
	}
	wg.Wait()

	var clients []*mcpClient
	var tools []Tool
	var failed error
	for i, st := range starts {
		if st.err != nil {
			if failed == nil {
				failed = fmt.Errorf("agent: mcp start %q: %w", servers[i].Command, st.err)
			}
			continue
		}
		clients = append(clients, st.client)
		tools = append(tools, st.tools...)
	}
	if failed != nil {
		closeMCP(clients)
		return nil, nil, failed
	}
	return clients, tools, nil
}

// addTools appends custom to own, refusing an incomplete tool or a name
// already taken.
func addTools(own, custom []Tool) ([]Tool, error) {
	seen := map[string]bool{}
	for _, t := range own {
		seen[t.Name] = true
	}
	for _, t := range custom {
		if missing := missingToolFields(t); missing != "" {
			return nil, fmt.Errorf("%w: tool %q has no %s", ErrInvalidTool, t.Name, missing)
		}
		if seen[t.Name] {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateTool, t.Name)
		}
		seen[t.Name] = true
		own = append(own, t)
	}
	return own, nil
}

// missingToolFields names the first required field a tool leaves unset, or ""
// when it is complete. Schema is required even for a tool that takes no
// arguments (use map[string]any{"type": "object"}) because providers disagree
// about what a null parameter schema means, and the disagreement surfaces as a
// rejected request rather than as a clear error here.
func missingToolFields(t Tool) string {
	switch {
	case strings.TrimSpace(t.Name) == "":
		return "Name"

	case t.Schema == nil:
		return "Schema"

	case t.Fn == nil:
		return "Fn"
	}

	return ""
}

func closeMCP(clients []*mcpClient) {
	for _, c := range clients {
		c.Close()
	}
}

// AllBuiltins returns the full standard coding built-in capability list.
func AllBuiltins() []string {
	return []string{
		"read",
		"edit",
		"write",
		"shell",
		"screenshot",
		"view_image",
		"grep",
		"glob",
		"git_checkpoint",
		toolGoal,
	}
}

// isBuiltinCapability reports whether name is a recognized built-in tool or
// capability bundle.
func isBuiltinCapability(name string) bool {
	switch name {
	case "read", toolRead,
		"edit",
		"write", toolWrite,
		"shell", toolExec, toolBashOutput, toolKillShell,
		"screenshot",
		"view_image",
		toolSearch,
		toolGlob,
		"git_checkpoint",
		toolTask,
		toolMemory, toolGoal, "brother", "judge":
		return true
	default:
		return false
	}
}

// resolveBuiltins builds only the listed built-in tools, preserving their order
// and rejecting unknown tool names. Listed means allowed: an empty list yields
// no built-in tools.
func resolveBuiltins(ws *Session, shells *BackgroundShells, lim Limits, names []string) ([]Tool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var out []Tool
	added := map[string]bool{}
	add := func(t Tool) {
		if !added[t.Name] {
			added[t.Name] = true
			out = append(out, t)
		}
	}
	for _, name := range names {
		switch name {
		case "read", toolRead:
			add(ReadFileTool(ws, lim))
		case "edit":
			add(EditTool(ws))
		case "write", toolWrite:
			add(WriteFileTool(ws))
		case "shell":
			add(BashTool(ws, shells, lim))
			add(BashOutputTool(shells, lim))
			add(KillShellTool(shells, lim))
		case toolExec:
			add(BashTool(ws, shells, lim))
		case toolBashOutput:
			add(BashOutputTool(shells, lim))
		case toolKillShell:
			add(KillShellTool(shells, lim))
		case "screenshot":
			add(ScreenshotTool(ws))
		case "view_image":
			add(ViewImageTool(ws))
		case toolSearch:
			add(GrepTool(ws, lim))
		case toolGlob:
			add(GlobTool(ws))
		case "git_checkpoint":
			add(GitCheckpointTool(ws))
		case toolTask:
			add(TodoTool(ws))
		case toolMemory, toolGoal, "brother", "judge":
			// They need the agent, not only the workspace; see just_tools.go.
		default:
			return nil, fmt.Errorf("%w: %q", ErrUnknownTool, name)
		}
	}
	return out, nil
}

// ownTools builds the agent's allowed built-in tools.
func (a *Agent) ownTools() ([]Tool, error) {
	own, err := resolveBuiltins(a.session, a.shells, a.limits, a.builtins)
	if err == nil && a.memory.store != nil {
		own = append(own, MemoryTool(a.memory.store, a.memory.project))
	}
	return own, err
}

// rebindTools rebuilds the tool list after the session or the explorer
// changed. Custom tools were validated by New and are appended as they are.
func (a *Agent) rebindTools() {
	own, _ := a.ownTools() // the names were accepted by New
	a.setTools(append(own, a.customTools...))
}

// Reset wipes the session and rebuilds the system prompt and tool set.
// Background shells are killed.
func (a *Agent) Reset() {
	a.endActivity()
	a.shells.KillAll()
	a.titleCh = nil

	a.session.Reset()
	a.keptTokens = 0
	a.guardTrips = 0
	a.adaptiveEffort = ""

	a.initSessionMessages()

	a.rebindTools()
}

// Undo reverts the last recorded file edit and tells the model it happened.
// Returns the path that was restored and true, or ("", false) if there was
// nothing to undo.
//
// Not safe to call while Step is running.
func (a *Agent) Undo() (string, bool) {
	e, ok := a.session.Undo()
	if !ok {
		return "", false
	}

	note := fmt.Sprintf("[the edit to %s was reverted; the file is back to its previous contents]", e.Path)
	if e.Created {
		if err := os.Remove(e.Path); err != nil && !os.IsNotExist(err) {
			return "", false
		}
		note = fmt.Sprintf("[the file %s was created by an edit that was reverted; it no longer exists]", e.Path)
	} else if err := WriteFileAtomic(e.Path, []byte(e.Before)); err != nil {
		return "", false
	}

	a.session.Append(Msg{Role: "system", Content: note})

	_ = a.session.Save()

	return e.Path, true
}

// Cd changes the agent's working directory. Returns the resolved
// absolute path on success.
func (a *Agent) Cd(target string) (string, error) {
	if err := a.session.SetCwd(target); err != nil {
		return "", err
	}

	_ = a.session.Save()
	a.noteActivity()

	return a.session.Cwd, nil
}

// Close releases resources held by the agent: background shells, file
// handles, etc. Idempotent.
func (a *Agent) Close() error {
	a.emit(context.Background(), Event{Kind: KindSessionEnd, Session: &SessionInfo{
		ID:       a.session.ID,
		Cwd:      a.session.Cwd,
		Path:     a.session.Path(),
		PrunerOn: true,
	}})

	a.endActivity()
	a.shells.KillAll()
	for _, c := range a.mcpClients {
		c.Close()
	}
	if a.tracer != nil {
		_ = a.tracer.store.Close()
	}
	if a.session != nil {
		if c, ok := a.session.runner.(io.Closer); ok {
			_ = c.Close()
		}
	}
	if store, ok := a.session.store.(io.Closer); ok {
		return store.Close()
	}
	return nil
}

// StartFresh begins a new session for a self-contained task. The previous
// transcript is kept beside it under its own id, so it stays listable, but
// none of it rides into the new task: an old history makes the model repeat
// its old approach, and an over-budget start clears the new task's own work.
func (a *Agent) StartFresh() {
	if a.session.Turn > 0 || len(a.session.Messages) > 1 {
		if a.session.store != nil {
			_, _ = a.session.store.SetAside(a.session.name, a.session.ID)
		}
	}
	a.Reset()
}

// buildSystemPrompt composes the system message: the embedder's role text,
// then the one rule about tools that the tool definitions themselves cannot
// express.
//
// It deliberately does NOT restate the tool catalog. Every request already
// carries the same tools in its "tools" field — name, description and full
// JSON Schema — put there by toolSpecs at the call boundary. Writing them
// into the system message as well bought nothing and was charged for twice:
// on axon's seven built-ins the duplicate catalog was ~8.4KB against a
// ~2.2KB role prompt, so roughly 2,100 tokens of every single request, on
// every call of every turn, restated what the API field beneath it already
// said. The model reads the native definitions structurally; it does not need
// them again as prose.
//
// The instruction below stays, because it is the one thing the tools field
// genuinely cannot say. Some providers hand back a model's native tool-call
// syntax as ordinary content instead of parsing it into tool_calls, and a
// turn that receives one reads as "the model is done" — see unusableReply,
// which exists to catch exactly that. Telling the model to use the real API
// makes the leak rarer; catching it makes the leak survivable.
func buildSystemPrompt(rolePromptText string, _ []Tool) string {
	var b strings.Builder

	b.WriteString(strings.TrimRight(rolePromptText, "\n"))
	b.WriteString("\n\nCall tools through the tool-calling API; a call written as text does not run.")

	return strings.TrimRight(b.String(), "\n")
}
