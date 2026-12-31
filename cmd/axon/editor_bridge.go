package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/atakang7/axon/v2/internal/atomicfile"

	"github.com/atakang7/axon/v2/coding/browser"
	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/coding/ui"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice"
)

// editorBridge implements the NDJSON contract used by extension/chat/runtime-process.js.
// Agent/session mutations are serialized; cancel remains available during Step.
type editorBridge struct {
	mu       sync.Mutex
	out      sync.Mutex
	outW     io.Writer
	wg       sync.WaitGroup
	agent    *axon.Agent
	cfg      config.Config
	settings axon.Settings
	trace    *ui.TraceLog
	syncer   *sessionSyncer
	busy     bool
	cancel   context.CancelFunc
	// prefs are the editor's model choices; route is the provider tag the
	// current model is routed to ("" lets OpenRouter route).
	prefs modelPrefs
	route string
	// reply is a command's payload, sent with its response.
	reply any
}

type editorRequest struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Text     string `json:"text"`
	Path     string `json:"path"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Mode     string `json:"mode"`
	// Tokens is the context limit a set_context_limit asks for: 0 means no
	// ceiling, a positive count is the ceiling.
	Tokens           int      `json:"tokens"`
	Query            string   `json:"query"`
	On               bool     `json:"on"`
	Route            string   `json:"route"`
	Filter           string   `json:"filter"`
	ReasoningEffort  string   `json:"reasoning_effort"`
	Maximizer        *bool    `json:"maximizer,omitempty"`
	WebSearch        *bool    `json:"web_search,omitempty"`
	ExcludeReasoning *bool    `json:"exclude_reasoning,omitempty"`
	Verbosity        *string  `json:"verbosity,omitempty"`
	Temperature      *float64 `json:"temperature,omitempty"`
	ClearTemp        bool     `json:"clear_temperature,omitempty"`
	ProviderSort     *string  `json:"provider_sort,omitempty"`
	ProviderZDR      *bool    `json:"provider_zdr,omitempty"`
	MiddleOut        *bool    `json:"middle_out,omitempty"`
	// Images and Files are attachments to a step: images go to the model as
	// image parts, files as paths it can read.
	Images []string `json:"images"`
	Files  []string `json:"files"`
}

func (b *editorBridge) write(v any) {
	b.out.Lock()
	defer b.out.Unlock()
	w := b.outW
	if w == nil {
		w = os.Stdout
	}
	_ = json.NewEncoder(w).Encode(v)
}

func (b *editorBridge) emit(ctx context.Context, e axon.Event) {
	ev := map[string]any{"kind": e.Kind.String(), "turn": e.Turn, "time": e.Time, "text": e.Text, "tool": e.Tool, "prune": e.Prune, "usage": e.Usage, "session": e.Session}
	if e.Err != nil {
		ev["error"] = e.Err.Error()
	}
	// The plan changes only through todo_write; its result carries the plan
	// so an editor can show it while the turn runs.
	if e.Kind == axon.KindToolResult && e.Tool != nil && e.Tool.Name == "todo_write" && b.agent != nil && b.agent.Session() != nil {
		ev["todos"] = append([]axon.Todo{}, b.agent.Session().Todos...)
	}
	b.write(map[string]any{"type": "event", "event": ev})
}

// Called with mu held and only while Step is idle.
func (b *editorBridge) state() map[string]any {
	s := b.agent.Session()
	session := map[string]any{"id": s.ID, "path": s.Path(), "cwd": s.Cwd, "title": s.Title, "turn": s.Turn, "messages": len(s.Messages), "edits": s.Edits, "task": s.CurrentTask}
	providers := map[string][]string{}
	for name, p := range b.settings.Providers {
		for model := range p.Models {
			providers[name] = append(providers[name], model)
		}
	}
	sessions := []map[string]any{}
	for _, s := range axon.ListSessions(b.agent.SessionsDir(), b.agent.SessionPath()) {
		item := map[string]any{"id": s.ID, "path": s.Path, "cwd": s.Cwd, "title": s.Title, "turn": s.Turn, "started_at": s.StartedAt, "current": s.Current}
		if fi, err := os.Stat(s.Path); err == nil {
			item["updated_at"] = fi.ModTime()
		}
		sessions = append(sessions, item)
	}
	// An empty pruner_model means the main model decides checkpoints; an
	// empty explorer_model means no explore tool.
	return map[string]any{"provider": b.cfg.Provider, "model": b.cfg.ModelName, "pruner_provider": b.cfg.Pruner.Provider, "pruner_model": b.cfg.Pruner.Model, "explorer_provider": b.cfg.Explorer.Provider, "explorer_model": b.cfg.Explorer.Model, "explorer_models": b.cfg.Explorer.Models,
		"prune_mode": b.settings.Pruner.Mode, "checkpoint_tokens": b.settings.Pruner.Trigger(b.settings.Model.Limit()), "checkpoints": len(s.Checkpoints),
		"context_limit": b.settings.Model.Limit().Resolved(),
		"providers":     providers, "session": session, "session_items": sessions, "busy": b.busy, "usage": map[string]any{"prompt": s.PromptTokens, "completion": s.CompletionTokens, "cost": s.Cost, "cached": s.CachedTokens, "requests": s.Requests, "explorer": s.ExplorerTokens}, "goal": s.ActiveGoalView(), "todos": todosOf(s),
		"favorites": b.prefs.Favorites, "route": b.route, "route_chosen": b.prefs.routeFor(b.cfg.ModelName) != "", "openrouter": isOpenRouterEndpoint(b.settings, b.cfg.Provider),
		"reasoning_effort":  b.settings.Model.ReasoningEffort,
		"exclude_reasoning": b.settings.Model.ExcludeReasoning,
		"web_search":        b.settings.Model.WebSearch,
		"verbosity":         b.settings.Model.Verbosity,
		"temperature":       b.settings.Model.Temperature,
		"provider_sort":     b.settings.Model.ProviderSort,
		"provider_zdr":      b.settings.Model.ProviderZDR,
		"middle_out":        b.settings.Model.MiddleOut,
		"vision":            modelSupportsVision(b.settings, b.cfg.Provider, b.cfg.ModelName),
		"browser":           browser.HasConfiguredBrowserMCP(b.cfg.MCPServers) || browser.Enabled(b.prefs.Browser),
		"browser_available": browser.HasConfiguredBrowserMCP(b.cfg.MCPServers) || browser.PickServer() != nil,
		"mentor":            mentorEnabled(b.prefs),
		"mentor_site":       orProvider(b.prefs.MentorSite, "chatgpt"),
		"maximizer":         b.prefs.Maximizer,
		"mentor_available":  browser.DiscoverMentorServer("") != nil}
}

func (b *editorBridge) respond(r editorRequest, err error) {
	v := map[string]any{"type": "response", "id": r.ID, "ok": err == nil}
	if err != nil {
		v["error"] = err.Error()
	}
	if b.reply != nil {
		v["data"] = b.reply
		b.reply = nil
	}
	if !b.busy {
		v["state"] = b.state()
	}
	b.write(v)
}

func runEditorBridge(l launch) error {
	return runEditorBridgeWithIO(os.Stdin, os.Stdout, l)
}

func runEditorBridgeWithIO(in io.Reader, out io.Writer, l launch) error {
	b := &editorBridge{outW: out, cfg: l.cfg, settings: l.settings, trace: l.trace, prefs: loadModelPrefs()}
	b.route = l.settings.Providers[l.cfg.Provider].Models[l.cfg.ModelName].Route // applied at startup by resolveConfig
	var err error
	b.agent, err = newAgent(l, fanOut(b.emit, l.trace.Emit), maxIterationsOnce)
	if err != nil {
		return err
	}
	stopLive, err := goLive(l.settings, b.agent.SessionPath())
	if err != nil {
		b.agent.Close()
		return err
	}
	b.syncer = &sessionSyncer{sink: runSink(l.settings)}
	stopPull := pullSessions(b.syncer.sink, b.agent.SessionsDir(), b.agent.SessionPath)
	defer stopPull()
	defer func() {
		b.agent.Close()
		final := map[string][]byte{}
		stopLive(final)
		b.syncer.close(final)
	}()
	b.write(map[string]any{"type": "ready", "state": b.state()})
	for _, w := range l.cfg.Warnings {
		b.notice(w)
	}

	voiceCtx, stopVoice := context.WithCancel(context.Background())
	defer stopVoice()
	fromVoice := make(chan voice.Request)
	go voice.WatchInbox(voiceCtx, presenceOf(b.agent, b.isBusy), fromVoice)

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 65536), 16*1024*1024)
	b.serve(scanLines(scanner), fromVoice)
	b.stop()
	return scanner.Err()
}

// scanLines sends each line scanned, and closes the channel at the end.
func scanLines(scanner *bufio.Scanner) <-chan []byte {
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			lines <- append([]byte(nil), scanner.Bytes()...)
		}
	}()
	return lines
}

// serve answers requests from the editor and from axon voice until the
// editor's input ends.
func (b *editorBridge) serve(lines <-chan []byte, fromVoice <-chan voice.Request) {
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				return
			}
			var r editorRequest
			if err := json.Unmarshal(line, &r); err != nil {
				b.notice("Invalid JSON request")
				continue
			}
			b.handle(r, "")
		case req := <-fromVoice:
			b.notice("Axon Voice: " + req.Text)
			b.handle(editorRequest{Type: "step", Text: req.Text}, req.Reply)
		}
	}
}

// handle runs one request. voiceReply is where axon voice waits for a spoken
// step's answer, and empty for the editor's own requests.
func (b *editorBridge) handle(r editorRequest, voiceReply string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case voiceReply != "" && b.busy:
		_ = atomicfile.Write(voiceReply, []byte("I'm busy right now."), 0o600)
	case r.Type == "cancel":
		if b.cancel != nil {
			b.cancel()
		}
		b.respond(r, nil)
	case b.busy:
		b.respond(r, errors.New("Stop the active turn before changing the session"))
	case r.Type == "step":
		b.startStep(r, voiceReply)
	default:
		b.respond(r, b.command(r))
	}
}

// startStep begins a turn in the background, so cancel stays readable while it
// runs. Called with mu held.
func (b *editorBridge) startStep(r editorRequest, voiceReply string) {
	if r.Text == "" && len(r.Images) == 0 && len(r.Files) == 0 {
		b.respond(r, errors.New("A prompt is required"))
		return
	}
	text, images, err := stepInput(r)
	if err != nil {
		b.respond(r, err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.busy = true
	b.respond(r, nil)
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer cancel()
		res, err := b.agent.StepWithImages(ctx, text, images)
		spoken := err
		if err != nil {
			spoken = fmt.Errorf("That failed: %w", err)
		}
		answerVoice(voiceReply, res, spoken)
		b.finishStep(err)
	}()
}

// finishStep reports a turn's end and makes the session available again.
func (b *editorBridge) finishStep(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy = false
	b.cancel = nil
	interrupted := errors.Is(err, axon.ErrInterrupted) || errors.Is(err, context.Canceled)
	result := map[string]any{"type": "turn_complete", "ok": err == nil, "interrupted": interrupted, "state": b.state()}
	if err != nil && !interrupted {
		result["error"] = err.Error()
	}
	b.write(result)
	b.syncer.turnDone(b.agent.SessionPath())
}

// stop cancels the running turn, if any, and waits for it to end.
func (b *editorBridge) stop() {
	b.mu.Lock()
	if b.cancel != nil {
		b.cancel()
	}
	b.mu.Unlock()
	b.wg.Wait()
}

func (b *editorBridge) isBusy() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.busy
}

func (b *editorBridge) notice(text string) {
	b.write(map[string]any{"type": "notice", "text": text})
}

// favoriteModels returns the catalog entries of the favourites, in their order.
func favoriteModels(models []catalogModel, favorites []string) []catalogModel {
	byID := map[string]catalogModel{}
	for _, m := range models {
		byID[m.ID] = m
	}
	var out []catalogModel
	for _, id := range favorites {
		if m, ok := byID[id]; ok {
			out = append(out, m)
		} else {
			out = append(out, catalogModel{ID: id, Name: id})
		}
	}
	return out
}
