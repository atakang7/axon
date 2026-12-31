package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/coding/ui"
	axon "github.com/atakang7/axon/v2/runtime"
)

// fakeOpenRouter serves the model catalog and per-model endpoints; any model
// named "bad/..." answers 500, and an "garbled/..." model answers non-JSON.
func fakeOpenRouter(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/models":
			fmt.Fprint(w, `{"data":[
				{"id":"m1","name":"Model One","context_length":200000,"pricing":{"prompt":"0.000001","completion":"0.000002"},"supported_parameters":["tools"],"architecture":{"input_modalities":["text","image"]}},
				{"id":"m2","name":"Model Two","context_length":100000,"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["temperature"]},
				{"id":"router/auto","name":"Auto","pricing":{"prompt":"-1","completion":"-1"},"supported_parameters":["tools"]}]}`)
		case strings.HasPrefix(r.URL.Path, "/models/bad/"):
			http.Error(w, "boom", http.StatusInternalServerError)
		case strings.HasPrefix(r.URL.Path, "/models/garbled/"):
			fmt.Fprint(w, "not json")
		case strings.HasSuffix(r.URL.Path, "/endpoints"):
			fmt.Fprint(w, `{"data":{"endpoints":[
				{"provider_name":"Alpha","tag":"alpha","context_length":200000,"pricing":{"prompt":"0.000001","completion":"0.000002","input_cache_read":"0.0000001"},"supported_parameters":["tools"],"status":0,"uptime_last_30m":99.5,"throughput_last_30m":{"p90":80}},
				{"provider_name":"Beta","context_length":8000,"pricing":{"prompt":"0.000003","completion":"0.000004"},"supported_parameters":[],"supports_implicit_caching":true,"quantization":"fp8"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := openRouterAPI
	openRouterAPI = srv.URL
	t.Cleanup(func() { openRouterAPI = old })
	return srv
}

// bridgeTest drives runEditorBridgeWithIO over pipes.
type bridgeTest struct {
	t    *testing.T
	in   *io.PipeWriter
	msgs chan map[string]any
	done chan error
	id   int
}

func startBridge(t *testing.T, cfg config.Config, settings axon.Settings, side sideModels, trace *ui.TraceLog) *bridgeTest {
	t.Helper()
	model, err := settings.NewClient(cfg.Provider, cfg.ModelName)
	if err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	b := &bridgeTest{t: t, in: inW, msgs: make(chan map[string]any, 1024), done: make(chan error, 1)}
	go func() {
		b.done <- runEditorBridgeWithIO(inR, outW, launch{cfg: cfg, settings: settings, model: model, side: side, trace: trace})
		_ = outW.Close()
	}()
	go func() {
		defer close(b.msgs)
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) == nil {
				b.msgs <- m
			}
		}
	}()
	b.until("ready")
	return b
}

func (b *bridgeTest) until(typ string) map[string]any {
	b.t.Helper()
	for {
		select {
		case m, ok := <-b.msgs:
			if !ok {
				b.t.Fatalf("bridge closed waiting for %s", typ)
			}
			if m["type"] == typ {
				return m
			}
		case <-time.After(10 * time.Second):
			b.t.Fatalf("timed out waiting for %s", typ)
		}
	}
}

// do sends a request and returns its response.
func (b *bridgeTest) do(req map[string]any) map[string]any {
	b.t.Helper()
	b.id++
	req["id"] = fmt.Sprint(b.id)
	line, _ := json.Marshal(req)
	if _, err := b.in.Write(append(line, '\n')); err != nil {
		b.t.Fatal(err)
	}
	for {
		m := b.until("response")
		if m["id"] == req["id"] {
			return m
		}
	}
}

func (b *bridgeTest) ok(req map[string]any) map[string]any {
	b.t.Helper()
	m := b.do(req)
	if m["ok"] != true {
		b.t.Fatalf("%v failed: %v", req["type"], m["error"])
	}
	return m
}

func (b *bridgeTest) fails(req map[string]any, want string) {
	b.t.Helper()
	m := b.do(req)
	if m["ok"] != false || !strings.Contains(fmt.Sprint(m["error"]), want) {
		b.t.Errorf("%v = %v, want error containing %q", req, m, want)
	}
}

func (b *bridgeTest) close() error {
	_ = b.in.Close()
	for range b.msgs {
	}
	return <-b.done
}

// bridgeSettings points a "fake" provider at the fake LLM through a path
// that reads as OpenRouter, with retries off.
func bridgeSettings(t *testing.T, e *cliEnv) (config.Config, axon.Settings) {
	t.Helper()
	s := axon.DefaultSettings()
	s.Session.DataDir = filepath.Join(e.root, "data")
	s.Memory.Disable = true
	s.Retry.MaxAttempts = 1
	s.Providers = map[string]axon.Endpoint{
		"fake": {BaseURL: e.llm.srv.URL + "/openrouter.ai", Models: map[string]axon.ModelOptions{"m1": {}, "m2": {}}},
	}
	cfg := config.Config{Name: "axon", Provider: "fake", ModelName: "m1", SystemPrompt: "test",
		Explorer: config.ExplorerRef{Models: []string{"m2"}}}
	return cfg, s
}

func TestEditorBridgeCommands(t *testing.T) {
	e := newCLIEnv(t)
	fakeOpenRouter(t)
	cfg, settings := bridgeSettings(t, e)
	trace, err := ui.NewTraceLog(filepath.Join(e.root, "trace.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer trace.Close()

	// The first turn writes a file and a plan, then answers.
	target := filepath.Join(e.work, "a.txt")
	// Side calls (naming the session) carry no tools; only agent turns count.
	turn := 0
	e.llm.reply = func(_ int, body map[string]any) []string {
		if body["tools"] == nil {
			return []string{textChunk("title"), usageChunk(1, 1)}
		}
		call := turn
		turn++
		switch call {
		case 0:
			args, _ := json.Marshal(map[string]any{"path": target, "content": "hello\n"})
			return []string{toolChunk("c1", "write_file", string(args)), usageChunk(5, 5)}
		case 1:
			return []string{toolChunk("c2", "todo_write", `{"todos":[{"content":"do it","status":"in_progress"}]}`), usageChunk(5, 5)}
		}
		return []string{textChunk("done"), usageChunk(5, 5)}
	}
	b := startBridge(t, cfg, settings, sideModels{}, trace)

	b.fails(map[string]any{"type": "step"}, "A prompt is required")
	b.fails(map[string]any{"type": "step", "text": "x", "images": []string{filepath.Join(e.root, "missing.png")}}, "")
	b.ok(map[string]any{"type": "step", "text": "write it"})
	var sawTodos bool
	for {
		m := <-b.msgs
		if ev, _ := m["event"].(map[string]any); ev != nil && ev["todos"] != nil {
			sawTodos = true
		}
		if m["type"] == "turn_complete" {
			if m["ok"] != true {
				t.Fatalf("turn failed: %v", m)
			}
			break
		}
	}
	if !sawTodos {
		t.Error("todo_write result did not carry the plan")
	}
	if data, _ := os.ReadFile(target); string(data) != "hello\n" {
		t.Fatalf("file = %q", data)
	}

	b.ok(map[string]any{"type": "undo"})
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Error("undo did not remove the written file")
	}
	b.fails(map[string]any{"type": "undo"}, "No edit could be restored")

	b.ok(map[string]any{"type": "set_prune_mode", "mode": string(axon.PruneLow)})
	b.ok(map[string]any{"type": "set_context_limit", "tokens": 60000})
	b.ok(map[string]any{"type": "change_cwd", "path": e.root})
	b.fails(map[string]any{"type": "change_cwd", "path": filepath.Join(e.root, "nope")}, "")

	m := b.ok(map[string]any{"type": "models", "query": "model", "filter": "free"})
	if d, _ := m["data"].(map[string]any); d == nil || d["free"] == nil {
		t.Errorf("models = %v", m)
	}
	b.ok(map[string]any{"type": "favorite", "model": "m1", "on": true})
	b.ok(map[string]any{"type": "set_browser", "on": true})
	b.ok(map[string]any{"type": "set_mentor", "on": true, "provider": "claude", "maximizer": true})

	m = b.ok(map[string]any{"type": "endpoints"})
	if d, _ := m["data"].(map[string]any); d == nil || d["model"] != "m1" {
		t.Errorf("endpoints = %v", m)
	}
	b.fails(map[string]any{"type": "endpoints", "model": "bad/x"}, "500")

	b.ok(map[string]any{"type": "select_route", "route": "alpha"})
	b.ok(map[string]any{"type": "select_route", "route": ""})
	b.fails(map[string]any{"type": "select_model", "provider": "nope", "model": "m1"}, "")
	b.ok(map[string]any{"type": "select_model", "provider": "fake", "model": "m2"})
	b.ok(map[string]any{"type": "set_reasoning_effort", "reasoning_effort": "high"})

	b.ok(map[string]any{"type": "select_pruner", "model": "m2"})
	b.ok(map[string]any{"type": "select_pruner", "model": ""})
	b.fails(map[string]any{"type": "select_pruner", "provider": "nope", "model": "m2"}, "")
	b.ok(map[string]any{"type": "select_explorer", "model": "m1"})
	b.ok(map[string]any{"type": "select_explorer", "model": ""})
	b.fails(map[string]any{"type": "select_explorer", "provider": "nope", "model": "m1"}, "")

	sessionPath := ""
	if st, ok := b.ok(map[string]any{"type": "get_state"})["state"].(map[string]any); ok {
		sessionPath, _ = st["session"].(map[string]any)["path"].(string)
	}
	if sessionPath == "" {
		t.Error("state has no session path")
	}
	b.ok(map[string]any{"type": "reset"})
	if sessionPath != "" {
		b.ok(map[string]any{"type": "switch_session", "path": sessionPath})
	}
	b.fails(map[string]any{"type": "switch_session", "path": ""}, "requires a path")

	if err := b.close(); err != nil {
		t.Fatal(err)
	}

	prefs := loadModelPrefs()
	if prefs.Model != "m2" || !prefs.Maximizer || prefs.MentorSite != "claude" || prefs.ReasoningEffort != "high" {
		t.Errorf("prefs = %+v", prefs)
	}
}

func TestEditorBridgeRejectsCommandsWhileBusyAndCancels(t *testing.T) {
	e := newCLIEnv(t)
	cfg, settings := bridgeSettings(t, e)
	release := make(chan struct{})
	e.llm.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", textChunk("thinking"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	t.Cleanup(func() { close(release) })
	b := startBridge(t, cfg, settings, sideModels{}, nil)
	b.ok(map[string]any{"type": "step", "text": "go"})
	b.fails(map[string]any{"type": "get_state"}, "Stop the active turn")
	b.ok(map[string]any{"type": "cancel"})
	if m := b.until("turn_complete"); m["interrupted"] != true {
		t.Errorf("cancelled turn = %v", m)
	}
	b.ok(map[string]any{"type": "cancel"}) // nothing to cancel

	// Closing input mid-turn cancels it and still returns.
	b.ok(map[string]any{"type": "step", "text": "again"})
	if err := b.close(); err != nil {
		t.Fatal(err)
	}
}

func TestEditorBridgeReportsFailedTurnsAndCatalogErrors(t *testing.T) {
	e := newCLIEnv(t)
	cfg, settings := bridgeSettings(t, e)
	openRouterAPI = "http://127.0.0.1:1"
	t.Cleanup(func() { openRouterAPI = "https://openrouter.ai/api/v1" })
	e.llm.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusBadRequest)
	})
	b := startBridge(t, cfg, settings, sideModels{}, nil)
	b.ok(map[string]any{"type": "step", "text": "go"})
	if m := b.until("turn_complete"); m["ok"] != false || m["error"] == nil {
		t.Errorf("failed turn = %v", m)
	}
	b.fails(map[string]any{"type": "models"}, "")

	// Without a user dir, saving choices fails.
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	b.fails(map[string]any{"type": "set_context_limit", "tokens": 1}, "")
	b.fails(map[string]any{"type": "select_pruner", "model": "m2"}, "")
	b.fails(map[string]any{"type": "select_explorer", "model": "m2"}, "")
	b.fails(map[string]any{"type": "favorite", "model": "m2", "on": true}, "")
	if err := b.close(); err != nil {
		t.Fatal(err)
	}
}

func TestEditorBridgeAgentStartFailure(t *testing.T) {
	e := newCLIEnv(t)
	cfg, settings := bridgeSettings(t, e)
	cfg.MCPServers = []config.MCPServer{{Command: filepath.Join(e.root, "nope")}}
	model, _ := settings.NewClient("fake", "m1")
	if err := runEditorBridgeWithIO(strings.NewReader(""), io.Discard, launch{cfg: cfg, settings: settings, model: model}); err == nil {
		t.Error("an agent that cannot start must fail the bridge")
	}
}

type madeUpButtonPlug struct{}

func (madeUpButtonPlug) Name() string                              { return "madeup" }
func (madeUpButtonPlug) Matches(name string, _ axon.Endpoint) bool { return name == "madeup" }
func (madeUpButtonPlug) AllowsUnlistedModels() bool                { return true }
func (madeUpButtonPlug) Controls() []axon.ModelControl {
	return []axon.ModelControl{
		{Key: "magic_turbo", Kind: axon.ControlBool, Label: "Magic turbo", Command: "/magic-turbo", Quick: true},
	}
}
func (p madeUpButtonPlug) ValidateOption(k string, v any) error {
	return axon.ValidateControlValue(p.Controls(), k, v)
}
func (madeUpButtonPlug) NewModel(b axon.ModelBuild) (axon.Model, error) {
	return axon.NewClient(axon.ClientConfig{
		Provider: b.Provider,
		TransformBody: func(_ context.Context, _ axon.Request, body map[string]any) {
			if v, ok := b.Model.Options["magic_turbo"].(bool); ok && v {
				body["magic_turbo"] = true
			}
		},
	})
}

func TestEditorBridgePlugButtonReachesRequestAndLegacyPrefsLoad(t *testing.T) {
	// Legacy models.json with top-level web_search/verbosity still loads into Options.
	var legacy modelPrefs
	if err := json.Unmarshal([]byte(`{"web_search":true,"verbosity":"high","provider_sort":"price","provider_zdr":true,"middle_out":true}`), &legacy); err != nil {
		t.Fatalf("unmarshal legacy prefs: %v", err)
	}
	if legacy.Options["web_search"] != true || legacy.Options["verbosity"] != "high" || legacy.Options["provider_sort"] != "price" || legacy.Options["provider_zdr"] != true || legacy.Options["middle_out"] != true {
		t.Fatalf("legacy prefs options = %+v", legacy.Options)
	}

	e := newCLIEnv(t)
	s := axon.DefaultSettings()
	s.Session.DataDir = filepath.Join(e.root, "data")
	s.Memory.Disable = true
	s.Retry.MaxAttempts = 1
	s.ModelPlugs = []axon.ModelPlug{madeUpButtonPlug{}}
	s.Providers = map[string]axon.Endpoint{
		"madeup": {BaseURL: e.llm.srv.URL, Models: map[string]axon.ModelOptions{"m1": {}}},
	}
	cfg := config.Config{Name: "axon", Provider: "madeup", ModelName: "m1", SystemPrompt: "test"}

	var sawMagic any
	e.llm.reply = func(_ int, body map[string]any) []string {
		if body["tools"] != nil {
			sawMagic = body["magic_turbo"]
		}
		return []string{textChunk("ok"), usageChunk(5, 5)}
	}

	b := startBridge(t, cfg, s, sideModels{}, nil)
	st := b.ok(map[string]any{"type": "get_state"})["state"].(map[string]any)
	ctrls, _ := st["model_controls"].([]any)
	if len(ctrls) != 1 || ctrls[0].(map[string]any)["key"] != "magic_turbo" {
		t.Fatalf("model_controls = %#v, want magic_turbo", ctrls)
	}
	b.fails(map[string]any{"type": "set_model_opts", "options": map[string]any{"unknown_knob": true}}, "unknown model option")
	b.ok(map[string]any{"type": "set_model_opts", "options": map[string]any{"magic_turbo": true}})
	b.ok(map[string]any{"type": "step", "text": "check magic"})
	if m := b.until("turn_complete"); m["ok"] != true {
		t.Fatalf("turn failed: %v", m)
	}
	if err := b.close(); err != nil {
		t.Fatal(err)
	}
	if sawMagic != true {
		t.Fatalf("made-up plug button value did not reach request body: got %#v", sawMagic)
	}
}
