package axon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/daemon"
	"github.com/atakang7/axon/v2/internal/helpers"
	"github.com/atakang7/axon/v2/internal/letters"
	"github.com/atakang7/axon/v2/internal/tools"
)

// New constructs an Agent. Built-in tools are always present; cfg.Tools
// are appended.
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
		sess = LoadOrCreateSessionAt(settings.Session.SessionFile())
	}
	if cfg.Cwd != "" {
		if err := sess.SetCwd(cfg.Cwd); err != nil {
			return nil, fmt.Errorf("agent: set cwd: %w", err)
		}
	}

	shells := tools.NewBackgroundShellsAt(settings.Session.BackgroundLogDir(os.Getpid()))
	limits := settings.Tools.Limits()

	// MCP servers and env discovery start together: each is a process or a
	// network probe, and in a row they cost their sum.
	type started struct {
		client *helpers.Helper
		tools  []helpers.Tool
		err    error
	}
	starts := make([]started, len(cfg.MCPServers))
	var envs *daemon.Envs
	var wg sync.WaitGroup
	for i, mc := range cfg.MCPServers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, t, err := helpers.Start(mc)
			starts[i] = started{c, t, err}
		}()
	}
	wg.Add(1)
	go func() { defer wg.Done(); envs = daemon.Find(context.Background(), sess.Cwd) }()
	wg.Wait()
	var mcpClients []*helpers.Helper
	var startErr error
	var absent []string
	type spare struct {
		Tool
		from string
	}
	var spares []spare // tools of optional servers: they give way to every other
	for i, st := range starts {
		if st.err != nil && cfg.MCPServers[i].Optional {
			absent = append(absent, cfg.MCPServers[i].Label()+" ("+letters.Line(st.err.Error(), 200)+")")
		} else if st.err != nil && startErr == nil {
			startErr = fmt.Errorf("agent: mcp start %q: %w", cfg.MCPServers[i].Command, st.err)
		}
		if st.client != nil {
			mcpClients = append(mcpClients, st.client)
		}
		if cfg.MCPServers[i].Optional {
			for _, t := range st.tools {
				spares = append(spares, spare{helperTool(t), cfg.MCPServers[i].Label()})
			}
			continue
		}
		for _, t := range st.tools {
			cfg.Tools = append(cfg.Tools, helperTool(t))
		}
	}
	if startErr != nil {
		for _, c := range mcpClients {
			c.Close()
		}
		return nil, startErr
	}

	if envs != nil {
		cfg.Tools = append(cfg.Tools, envTools(envs)...)
	}

	a := &Agent{
		model:           cfg.Model,
		session:         sess,
		shells:          shells,
		envs:            envs,
		limits:          limits,
		prunerModel:     cfg.Pruner,
		onEvent:         cfg.OnEvent,
		systemPrompt:    cfg.SystemPrompt,
		excludeBuiltins: cfg.ExcludeBuiltins,
		mcpClients:      mcpClients,
		absent:          absent,
		settings:        settings,
		titleModel:      cfg.TitleModel,
		maxIterations:   cfg.MaxIterations,
		resultNote:      cfg.ResultNote,
		note:            cfg.Note,
	}
	for _, m := range append([]Model{cfg.Explorer}, cfg.Explorers...) {
		if m != nil {
			a.explorers = append(a.explorers, m)
		}
	}
	toolset := a.ownTools()
	seen := map[string]bool{}
	for _, t := range toolset {
		seen[t.Name] = true
	}

	for _, t := range cfg.Tools {
		if missing := missingToolFields(t); missing != "" {
			closeMCP(mcpClients)
			return nil, fmt.Errorf("%w: tool %q has no %s", ErrInvalidTool, t.Name, missing)
		}
		if seen[t.Name] {
			closeMCP(mcpClients)
			return nil, fmt.Errorf("%w: %q", ErrDuplicateTool, t.Name)
		}
		seen[t.Name] = true
		toolset = append(toolset, t)
	}
	for _, t := range spares {
		if seen[t.Name] {
			a.absent = append(a.absent, fmt.Sprintf("%q of %s (another tool has that name)", t.Name, t.from))
			continue
		}
		seen[t.Name] = true
		cfg.Tools = append(cfg.Tools, t.Tool)
		toolset = append(toolset, t.Tool)
	}
	a.customTools = cfg.Tools
	a.tools = a.withDelegate(toolset)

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

	return a, nil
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

func helperTool(t helpers.Tool) Tool {
	return Tool{Name: t.Name, Description: t.Description, Schema: t.Parameters, Fn: t.Call}
}

func closeMCP(clients []*helpers.Helper) {
	for _, c := range clients {
		c.Close()
	}
}

// builtinTools binds the built-in tool set to this agent's capabilities. Each
// tool receives only what it needs: a Workspace for the filesystem tools, the
// shell registry for the process tools, and the caps it must obey. None of them gets the Session itself, and none of them reads
// the environment — this is the single place those decisions are made.
func builtinTools(ws *Session, shells *tools.BackgroundShells, lim Limits, exclude []string) []Tool {
	// The standard vocabulary (std_tools.go). The goal and checkpoint tools
	// are gone from the model's view: verification is computed by the loop
	// (verify.go) and the context is kept by the runtime.
	all := []Tool{
		tools.ReadFileTool(ws, lim),
		tools.EditTool(ws),
		tools.WriteFileTool(ws),
		tools.BashTool(ws, shells, lim),
		tools.ScreenshotTool(ws, filepath.Join(SessionConfig{}.Root(), "axon-shots")), // kept with the sessions, not in temp: the chat shows them later
		ViewImageTool(ws),
		tools.BashOutputTool(shells, lim),
		tools.KillShellTool(shells, lim),
		tools.GrepTool(ws, lim),
		tools.GlobTool(ws),
		GitCheckpointTool(ws),
	}
	return withoutExcluded(all, exclude)
}

func withoutExcluded(tools []Tool, exclude []string) []Tool {
	if len(exclude) == 0 {
		return tools
	}

	skip := make(map[string]bool, len(exclude))
	for _, name := range exclude {
		skip[name] = true
	}

	kept := tools[:0]
	for _, t := range tools {
		if !skip[t.Name] {
			kept = append(kept, t)
		}
	}

	return kept
}

// ownTools is every tool the runtime provides: the built-ins, plus checkpoint
// and, when an explorer model is set, explore. Those two are bound to the
// agent rather than the session, because they act on its context and models.
func (a *Agent) ownTools() []Tool {
	own := builtinTools(a.session, a.shells, a.limits, nil)
	own = withoutExcluded(own, a.excludeBuiltins)
	if a.lookOnly {
		own = slices.DeleteFunc(own, func(t Tool) bool { return !looking[t.Name] })
	}
	return own
}

// looking are the built-in tools that change nothing.
var looking = map[string]bool{toolRead: true, toolSearch: true, toolGlob: true, "view_image": true}

// LookOnly leaves the agent only the tools that change nothing, or gives it
// all of them back. A custom tool may do anything, so it is taken away too.
//
// Not safe to call while Step is running.
func (a *Agent) LookOnly(only bool) {
	if a.lookOnly != only {
		a.lookOnly = only
		a.rebindTools()
	}
}

// rebindTools rebuilds the tool list after the session or the explorer
// changed. Custom tools were validated by New and are appended as they are.
func (a *Agent) rebindTools() {
	if a.lookOnly {
		a.tools = a.ownTools()
		return
	}
	a.tools = a.withDelegate(append(a.ownTools(), a.customTools...))
}

// Reset wipes the session and rebuilds the system prompt and tool set.
// Background shells are killed.
func (a *Agent) Reset() {
	a.endCommands()
	a.titleCh = nil

	a.session.Reset()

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
	} else if err := tools.WriteFileAtomic(e.Path, []byte(e.Before)); err != nil {
		return "", false
	}

	a.session.Append(Msg{Role: "system", Content: note})

	a.save(context.Background())

	return e.Path, true
}

// Cd changes the agent's working directory. Returns the resolved
// absolute path on success.
func (a *Agent) Cd(target string) (string, error) {
	if err := a.session.SetCwd(target); err != nil {
		return "", err
	}

	a.save(context.Background())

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

	if a.turnCancel.Load() == nil { // there may be room by now
		if a.unsaved.Load() {
			_ = a.session.Save()
		}
		a.saveOwed()
	}
	a.endCommands()
	for _, c := range a.mcpClients {
		c.Close()
	}

	return nil
}

// save keeps the talk on disk. When that fails the work goes on, for the user
// may be asking for the very thing that makes room, and they hear of it once.
// Every later save writes the whole talk, so nothing is missing from then on.
func (a *Agent) save(ctx context.Context) {
	err := a.session.Save()
	if err == nil {
		a.saveOwed()
	}
	if told := a.unsaved.Swap(err != nil); err == nil || told {
		return
	}
	var file *fs.PathError
	if errors.As(err, &file) {
		err = file.Err
	}
	a.emit(ctx, Event{Kind: KindError, Text: "session not persisted",
		Err: fmt.Errorf("I can't save this talk: %w. The work goes on, but closing Axon now would lose what was said since", err)})
}

func (a *Agent) saveOwed() {
	maps.DeleteFunc(a.owed, func(_ string, s *Session) bool { return s.Save() == nil })
}

// endCommands stops what the session's commands left running, on this machine
// and on others, so nothing outlives the work it was for.
func (a *Agent) endCommands() {
	a.shells.KillAll()
	if a.envs != nil {
		a.envs.StopAll()
	}
}

// StartFresh begins a new session for a self-contained task. The previous
// transcript is kept beside it under its own id, so it stays listable, but
// none of it rides into the new task: an old history makes the model repeat
// its old approach, and an over-budget start clears the new task's own work.
func (a *Agent) StartFresh() {
	if a.session.Turn > 0 || len(a.session.Messages) > 1 {
		path := a.SessionPath()
		beside := func(id string) string { return strings.TrimSuffix(path, ".json") + "-" + id + ".json" }
		if err := atomicfile.Replace(path, beside(a.session.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			// Something holds the old talk where it is, so the new one goes beside it.
			a.session.MoveTo(beside(strconv.FormatInt(time.Now().UnixNano(), 10)))
		}
	}
	a.Reset()
}
