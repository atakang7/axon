package main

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
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"

	envcli "github.com/atakang7/axon/v2/env/cli"
	"github.com/atakang7/axon/v2/plug/clickhouse"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice"
)

// profileFor writes to out where the CPU goes, one file per stretch of time.
func profileFor(out string, each time.Duration) {
	for i := 1; ; i++ {
		f, err := os.Create(fmt.Sprintf("%s-%d.cpu", out, i))
		if err != nil {
			return
		}
		_ = pprof.StartCPUProfile(f)
		time.Sleep(each)
		pprof.StopCPUProfile()
		_ = f.Close()
	}
}

// TestMain lets the test binary stand in for the Node mentor bridge: copied
// to a temp bin dir as "node", it is started with --mode=browser or
// --mode=mentor and then answers as a minimal MCP server with no tools.
//
// With AXON_TEST_PIDS set it is axon itself, and leaves its process number in
// that folder.
func TestMain(m *testing.M) {
	// Agents made by a test are nobody's to see.
	announce = func() func(axon.Activity) { return nil }
	if dir := os.Getenv("AXON_TEST_PIDS"); dir != "" {
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprint(os.Getpid())), []byte(os.Getenv(envcli.ChildEnv)), 0o600)
		// Written here as well: a busy PC takes a while to get to the child.
		outlives = func(pid int) { _ = os.WriteFile(filepath.Join(dir, fmt.Sprint(pid)), nil, 0o600) }
		if os.Getenv("AXON_TEST_NO_CALL_LIMIT") != "" {
			voice.DisableCallLimits()
		}
		if out := os.Getenv("AXON_TEST_PROFILE"); out != "" && os.Getenv(envcli.ChildEnv) == "1" {
			go profileFor(out, 25*time.Second)
		}
		if os.Getenv(envcli.ChildEnv) == "1" {
			go crashWhenAsked(filepath.Join(dir, "crash"))
		}
		clickhouse.Delay = 100 * time.Millisecond
		if d, err := time.ParseDuration(os.Getenv("AXON_TEST_COPY_DELAY")); err == nil {
			clickhouse.Delay = d
		}
		main()
		os.Exit(0)
	}
	if mode := os.Getenv("AXON_TEST_FAKE_CANDIDATE"); mode != "" {
		os.Exit(fakeCandidate(mode, os.Args[1:]))
	}
	for _, a := range os.Args[1:] {
		if a == "--mode=browser" || a == "--mode=mentor" {
			fakeMCPServer(os.Stdin, os.Stdout)
			os.Exit(0)
		}
	}
	// A test must not find or talk to this computer's own daemon.
	for k, v := range map[string]string{"AXON_ENVS": "off", "AXON_ENV_NEIGHBOURS": "off", "AXON_ENV_LISTEN": "127.0.0.1:1"} {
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
	voice.ResetBoard()
	code := m.Run()
	_ = os.RemoveAll(own)
	os.Exit(code)
}

// crashWhenAsked is a bug in this program, met when the file ask appears.
func crashWhenAsked(ask string) {
	for os.Remove(ask) != nil {
		time.Sleep(10 * time.Millisecond)
	}
	var nobodyMadeThisMap map[string]int
	nobodyMadeThisMap["x"] = 1
}

// fakeCandidate plays a downloaded release binary for the update smoke test.
// mode picks how it misbehaves: ok, badversion, failversion, failmodel, empty.
func fakeCandidate(mode string, args []string) int {
	if len(args) > 0 && args[0] == "-version" {
		switch mode {
		case "failversion":
			fmt.Println("crash")
			return 1
		case "badversion":
			fmt.Println("hello")
			return 0
		}
		fmt.Println("axon v9.9.9")
		return 0
	}
	switch mode {
	case "failmodel":
		fmt.Println("no model")
		return 1
	case "empty":
		return 0
	}
	fmt.Println("OK")
	return 0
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
	srv   *httptest.Server
	mu    sync.Mutex
	calls int
	reply func(call int, body map[string]any) []string
}

func textChunk(s string) string {
	b, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]any{"content": s}}}})
	return string(b)
}

func usageChunk(in, out int) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": in, "completion_tokens": out}})
	return string(b)
}

func toolChunk(id, name, args string) string {
	b, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]any{"tool_calls": []map[string]any{{
		"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args},
	}}}}}})
	return string(b)
}

func newFakeLLM(t *testing.T) *fakeLLM {
	t.Helper()
	f := &fakeLLM{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		call := f.calls
		f.calls++
		reply := f.reply
		f.mu.Unlock()
		chunks := []string{textChunk("ok"), usageChunk(10, 2)}
		if reply != nil {
			chunks = reply(call, body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// cliEnv is a hermetic home for one test: config, data, cache and PATH all
// point into a temp dir, and nothing reaches the network or the real Chrome.
type cliEnv struct {
	root, xdg, userDir, work, bin string
	llm                           *fakeLLM
	runtime, agent                string // the two halves of axon.yaml
}

func newCLIEnv(t *testing.T) *cliEnv {
	t.Helper()
	root := t.TempDir()
	e := &cliEnv{root: root, xdg: filepath.Join(root, "xdg"), work: filepath.Join(root, "work"), bin: filepath.Join(root, "bin")}
	e.userDir = filepath.Join(e.xdg, "axon")
	for _, d := range []string{e.userDir, e.work, e.bin, filepath.Join(root, "home"), filepath.Join(root, "cache")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(root, "home")
	set := map[string]string{
		"XDG_CONFIG_HOME": e.xdg, "HOME": home, "USERPROFILE": home,
		"AXON_DATA_DIR": filepath.Join(root, "data"), "LOCALAPPDATA": filepath.Join(root, "cache"),
		"XDG_CACHE_HOME": filepath.Join(root, "cache"), "AXON_MEMORY": filepath.Join(root, "memory.db"),
		"PATH": e.bin, "ProgramFiles": filepath.Join(root, "none"), "ProgramFiles(x86)": filepath.Join(root, "none"),
		"AXON_NO_AUTO_UPDATE": "1", "AXON_ENV_INSTALL": "off", "AXON_AUTO_UPDATE_DEV": "", "AXON_MENTOR": "", "AXON_MODE": "",
		"LLM_PROVIDER": "", "LLM_MODEL": "", "AXON_CONFIG": "", "AXON_ENV": "", "AXON_NO_EXPLORER": "",
		"AXON_BRIDGE_SCRIPT": "", "AXON_RELEASE_API": "", "AXON_MAX_ITERATIONS": "",
	}
	for k, v := range set {
		t.Setenv(k, v)
	}
	t.Chdir(e.work)
	e.llm = newFakeLLM(t)
	e.writeAxon(t, e.llm.srv.URL)
	e.writeAgent(t, "provider: fake\nmodel: m1\n")
	e.writePrefs(t, `{"browser":false,"mentor":false}`)
	return e
}

func (e *cliEnv) writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *cliEnv) writeAxon(t *testing.T, baseURL string) {
	t.Helper()
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY=k\n")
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
	e.writeFile(t, filepath.Join(e.userDir, "axon.yaml"), e.runtime+e.agent)
}

// writeAgent writes the coding agent's keys into the one config, after the
// runtime half writeAxon set.
func (e *cliEnv) writeAgent(t *testing.T, body string) {
	t.Helper()
	e.agent = body
	e.writeFile(t, filepath.Join(e.userDir, "axon.yaml"), e.runtime+body)
}

func (e *cliEnv) writePrefs(t *testing.T, body string) {
	t.Helper()
	e.writeFile(t, filepath.Join(e.userDir, "models.json"), body)
}

// installFakeBrowser makes Chrome and node discoverable: an empty chrome
// executable and this test binary as node.
func (e *cliEnv) installFakeBrowser(t *testing.T) {
	t.Helper()
	exe := ""
	chrome := "chrome"
	if runtime.GOOS == "windows" {
		exe, chrome = ".exe", "chrome.exe"
	}
	e.writeFile(t, filepath.Join(e.bin, chrome), "")
	_ = os.Chmod(filepath.Join(e.bin, chrome), 0o755)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.bin, "node"+exe), data, 0o755); err != nil {
		t.Fatal(err)
	}
}

// captureStdout runs f with os.Stdout and os.Stderr redirected, returning both.
func captureStdout(t *testing.T, f func()) (string, string) {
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
