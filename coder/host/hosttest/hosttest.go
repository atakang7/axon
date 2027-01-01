// Package hosttest gives tests of Coder and its windows a home of their own: a
// fake model, a fake catalog and folders nobody else uses.
package hosttest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/atakang7/axon/v2/coder/browser"
	"github.com/atakang7/axon/v2/coder/config"
	axon "github.com/atakang7/axon/v2/runtime"
)

// Catalog serves the model catalog and per-model endpoints. Any model named
// "bad/..." answers 500, and a "garbled/..." one answers something that is no
// JSON. api is the address to point at it for this test.
func Catalog(t *testing.T, api *string) {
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
	old := *api
	*api = srv.URL
	t.Cleanup(func() { *api = old })
}

// Settings points a "fake" provider at the fake LLM through a path
// that reads as OpenRouter, with retries off.
func Settings(t *testing.T, e *Env) (config.Config, axon.Settings) {
	t.Helper()
	s := axon.DefaultSettings()
	s.Session.DataDir = filepath.Join(e.Root, "data")
	s.Memory.Disable = true
	s.Retry.MaxAttempts = 1
	s.Providers = map[string]axon.Endpoint{
		"fake": {BaseURL: e.LLM.Srv.URL + "/openrouter.ai", Models: map[string]axon.ModelOptions{"m1": {}, "m2": {}}},
	}
	cfg := config.Config{Name: "axon", Provider: "fake", ModelName: "m1", SystemPrompt: "test",
		Explorer: config.ExplorerRef{Models: []string{"m2"}}}
	return cfg, s
}

// Main runs a package's tests away from this computer: no daemon of its
// own is found, and nothing is written to this person's files. before runs
// once that holds.
//
// It also lets the test binary stand in for the Node mentor bridge: copied to
// a temp bin dir as "node", it is started with --mode=browser or --mode=mentor
// and then answers as a minimal MCP server with no tools.
func Main(m *testing.M, before ...func()) int {
	for _, a := range os.Args[1:] {
		if a == "--mode=browser" || a == "--mode=mentor" {
			fakeMCPServer(os.Stdin, os.Stdout)
			os.Exit(0)
		}
	}
	// A test must not find or talk to this computer's own daemon.
	for k, v := range map[string]string{"AXON_ENVS": "off", "AXON_ENV_NEIGHBOURS": "off", "AXON_ENV_LISTEN": "127.0.0.1:1",
		// Nor this person's database, or wait for it where it cannot be reached:
		// what is not on this computer fails at once.
		"HTTPS_PROXY": "http://127.0.0.1:1", "NO_PROXY": "127.0.0.1,localhost"} {
		_ = os.Setenv(k, v)
	}
	// Nor may it write to this user's own settings, traces, voice memory or call
	// counts. What go built before stays usable.
	own, err := os.MkdirTemp("", "axon-test-config")
	if err != nil {
		panic(err)
	}
	if cache, err := os.UserCacheDir(); err == nil && os.Getenv("GOCACHE") == "" {
		_ = os.Setenv("GOCACHE", filepath.Join(cache, "go-build"))
	}
	for _, k := range []string{"XDG_CONFIG_HOME", "LOCALAPPDATA", "XDG_CACHE_HOME"} {
		_ = os.Setenv(k, own)
	}
	_ = os.Unsetenv("AXON_ENV")
	if browser.EmbeddedMentorBridge == nil {
		browser.EmbeddedMentorBridge = fstest.MapFS{"mentor-bridge.cjs": {Data: []byte("// the fake node never reads this\n")}}
	}
	for _, f := range before {
		f()
	}
	defer os.RemoveAll(own)
	return m.Run()
}

func fakeMCPServer(in io.Reader, out io.Writer) {
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		var req struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		var result any = map[string]any{}
		if req.Method == "tools/list" {
			result = map[string]any{"tools": []any{}}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
		_, _ = out.Write(append(b, '\n'))
	}
}

// fakeLLM is an OpenAI-compatible endpoint. Each request is answered by
// reply(call), whose items are SSE data payloads; "" means a plain text
// answer "ok" with usage.
type fakeLLM struct {
	Srv   *httptest.Server
	mu    sync.Mutex
	calls int
	reply func(call int, body map[string]any) []string
}

// Script decides what the model answers. It locks, because another process asks
// and the race detector cannot follow that.
func (f *fakeLLM) Script(reply func(call int, body map[string]any) []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reply = reply
}

func TextChunk(s string) string {
	b, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]any{"content": s}}}})
	return string(b)
}

func UsageChunk(in, out int) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": in, "completion_tokens": out}})
	return string(b)
}

func ToolChunk(id, name, args string) string {
	b, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]any{"tool_calls": []map[string]any{{
		"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args},
	}}}}}})
	return string(b)
}

func newFakeLLM(t *testing.T) *fakeLLM {
	t.Helper()
	f := &fakeLLM{}
	f.Srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		call := f.calls
		f.calls++
		reply := f.reply
		f.mu.Unlock()
		chunks := []string{TextChunk("ok"), UsageChunk(10, 2)}
		if reply != nil {
			chunks = reply(call, body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(f.Srv.Close)
	return f
}

// Env is a hermetic home for one test: config, data, cache and PATH all
// point into a temp dir, and nothing reaches the network or the real Chrome.
type Env struct {
	Root, xdg, UserDir, Work, Bin string
	LLM                           *fakeLLM
	runtime, agent                string // the two halves of axon.yaml
}

func New(t *testing.T) *Env {
	t.Helper()
	root := t.TempDir()
	e := &Env{Root: root, xdg: filepath.Join(root, "xdg"), Work: filepath.Join(root, "work"), Bin: filepath.Join(root, "bin")}
	e.UserDir = filepath.Join(e.xdg, "axon")
	for _, d := range []string{e.UserDir, e.Work, e.Bin, filepath.Join(root, "home"), filepath.Join(root, "cache")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(root, "home")
	set := map[string]string{
		"XDG_CONFIG_HOME": e.xdg, "HOME": home, "USERPROFILE": home,
		"AXON_DATA_DIR": filepath.Join(root, "data"), "LOCALAPPDATA": filepath.Join(root, "cache"),
		"XDG_CACHE_HOME": filepath.Join(root, "cache"), "AXON_MEMORY": filepath.Join(root, "memory.db"),
		"PATH": e.Bin, "ProgramFiles": filepath.Join(root, "none"), "ProgramFiles(x86)": filepath.Join(root, "none"),
		"AXON_NO_AUTO_UPDATE": "1", "AXON_ENV_INSTALL": "off", "AXON_AUTO_UPDATE_DEV": "", "AXON_MENTOR": "", "AXON_MODE": "",
		"LLM_PROVIDER": "", "LLM_MODEL": "", "AXON_CONFIG": "", "AXON_ENV": "", "AXON_NO_EXPLORER": "",
		"AXON_BRIDGE_SCRIPT": "", "AXON_RELEASE_API": "", "AXON_MAX_ITERATIONS": "",
	}
	for k, v := range set {
		t.Setenv(k, v)
	}
	t.Chdir(e.Work)
	e.LLM = newFakeLLM(t)
	e.WriteAxon(t, e.LLM.Srv.URL)
	e.WriteAgent(t, "provider: fake\nmodel: m1\n")
	e.WritePrefs(t, `{"browser":false,"mentor":false}`)
	return e
}

func (e *Env) WriteFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *Env) WriteAxon(t *testing.T, baseURL string) {
	t.Helper()
	e.WriteFile(t, filepath.Join(e.UserDir, ".env"), "FAKE_KEY=k\n")
	e.runtime = fmt.Sprintf(`providers:
  fake:
    base_url: %s
    api_key: ${FAKE_KEY}
    models:
      m1:
      m2:
memory:
  disable: true
retry:
  max_attempts: 1
`, baseURL)
	e.WriteFile(t, filepath.Join(e.UserDir, "axon.yaml"), e.runtime+e.agent)
}

// WriteAgent writes the coding agent's keys into the one config, after the
// runtime half WriteAxon set.
func (e *Env) WriteAgent(t *testing.T, body string) {
	t.Helper()
	e.agent = body
	e.WriteFile(t, filepath.Join(e.UserDir, "axon.yaml"), e.runtime+body)
}

func (e *Env) WritePrefs(t *testing.T, body string) {
	t.Helper()
	e.WriteFile(t, filepath.Join(e.UserDir, "models.json"), body)
}

// InstallFakeBrowser makes Chrome and node discoverable: an empty chrome
// executable and this test binary as node.
func (e *Env) InstallFakeBrowser(t *testing.T) {
	t.Helper()
	exe := ""
	chrome := "chrome"
	if runtime.GOOS == "windows" {
		exe, chrome = ".exe", "chrome.exe"
	}
	e.WriteFile(t, filepath.Join(e.Bin, chrome), "")
	_ = os.Chmod(filepath.Join(e.Bin, chrome), 0o755)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.Bin, "node"+exe), data, 0o755); err != nil {
		t.Fatal(err)
	}
}

// Output runs f with os.Stdout and os.Stderr redirected, returning both.
func Output(t *testing.T, f func()) (string, string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	ro, wo, _ := os.Pipe()
	re, we, _ := os.Pipe()
	os.Stdout, os.Stderr = wo, we
	var out, errb strings.Builder
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&out, ro) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&errb, re) }()
	defer func() {
		os.Stdout, os.Stderr = oldOut, oldErr
	}()
	f()
	wo.Close()
	we.Close()
	wg.Wait()
	os.Stdout, os.Stderr = oldOut, oldErr
	return out.String(), errb.String()
}
