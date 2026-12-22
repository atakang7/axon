package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestHelperFakeRunnerCLI is invoked as a subprocess by ClaudeDriver and
// CodexDriver in TestUniversalRunnerBus_ClaudeCodexAntigravityAndAxon, making
// the test 100% identical on Windows, macOS, and Linux without shell scripts.
func TestHelperFakeRunnerCLI(t *testing.T) {
	mode := os.Getenv("AXON_FAKE_RUNNER_MODE")
	if mode == "" {
		return
	}
	joined := strings.Join(os.Args, " ")
	switch mode {
	case "claude":
		fmt.Println(`{"type":"system","session_id":"claude-uuid-77"}`)
		fmt.Println(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit"}]}}`)
		res, _ := json.Marshal(map[string]any{
			"type":       "result",
			"session_id": "claude-uuid-77",
			"result":     "Claude built endpoint args=" + joined,
		})
		fmt.Println(string(res))
	case "codex":
		fmt.Println(`{"type":"thread.started","thread_id":"codex-th-88"}`)
		fmt.Println(`{"type":"item.started","item":{"type":"command_execution"}}`)
		res, _ := json.Marshal(map[string]any{
			"type": "item.completed",
			"item": map[string]any{
				"type": "agent_message",
				"text": "Codex passed tests args=" + joined,
			},
		})
		fmt.Println(string(res))
	}
	os.Exit(0)
}

func TestUniversalRunnerBus_ClaudeCodexAntigravityAndAxon(t *testing.T) {
	ws := t.TempDir()
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	// Set env vars via t.Setenv? Even cleaner: pass -test.run=TestHelperFakeRunnerCLI via ExtraArgs
	// and inspect args to distinguish claude (-p) vs codex (exec)!
	t.Setenv("AXON_FAKE_RUNNER_MODE", "auto")

	// Fake Connect HTTP+JSON Antigravity Language Server.
	var agyPolls atomic.Int32
	agyMux := http.NewServeMux()
	agyMux.HandleFunc("POST /product.v1.ConversationService/CreateConversation", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Connect-Protocol-Version") != "1" || r.Header.Get("x-antigravity-csrf-token") != "secret-csrf" {
			http.Error(w, "missing connect headers", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"conversation":{"id":"agy-conv-55"}}`))
	})
	agyMux.HandleFunc("POST /product.v1.ConversationService/GetConversation", func(w http.ResponseWriter, _ *http.Request) {
		n := agyPolls.Add(1)
		state := "RUN_STATE_RUNNING"
		if n >= 2 {
			state = "RUN_STATE_IDLE"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": map[string]string{
				"runState": state,
				"summary":  "Antigravity refactored component cleanly",
			},
		})
	})

	agyDrv := &AntigravityDriver{
		Address:      "agy.local",
		CSRFToken:    "secret-csrf",
		BaseFolder:   ws,
		PollInterval: 10 * time.Millisecond,
		HTTP: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			agyMux.ServeHTTP(rec, r)
			return rec.Result(), nil
		})},
	}

	bus := NewBus("axon",
		FuncDriver{
			RunnerKind:  "axon",
			RunnerLabel: "Axon",
			Factory: func(_ context.Context, _ control.SpawnSpec, _ string) (control.WorkerHandle, error) {
				return stubAxonHandle{}, nil
			},
		},
		&ClaudeDriver{Bin: selfExe, BaseFolder: ws, ExtraArgs: []string{"-test.run=TestHelperFakeRunnerAuto"}},
		&CodexDriver{Bin: selfExe, BaseFolder: ws, ExtraArgs: []string{"-test.run=TestHelperFakeRunnerAuto"}},
		agyDrv,
	)

	if len(bus.List()) != 4 {
		t.Fatalf("expected 4 runners on Bus, got %d", len(bus.List()))
	}

	mgr := control.NewManager("zperson", bus.Factory())
	defer mgr.Stop(context.Background(), "all")

	ctx := context.Background()
	evs, _ := mgr.Subscribe(ctx)

	waitDone := func(agentID string) string {
		deadline := time.After(4 * time.Second)
		for {
			select {
			case ev := <-evs:
				if ev.AgentID == agentID && ev.Kind == control.EventTurnDone {
					return ev.Summary
				}
				if ev.AgentID == agentID && ev.Kind == control.EventAgentError {
					t.Fatalf("runner %s errored: %s", agentID, ev.Summary)
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %s EventTurnDone", agentID)
			}
		}
	}

	// 1. Test Claude Code multi-turn --resume!
	clAgent, err := mgr.Spawn(ctx, control.SpawnSpec{
		Name:          "api-builder",
		Runner:        "claude",
		Cwd:           ws,
		InitialPrompt: "Create users route",
	})
	if err != nil {
		t.Fatalf("Spawn claude: %v", err)
	}
	sum1 := waitDone(clAgent.ID)
	if !strings.Contains(sum1, "Claude built endpoint") {
		t.Fatalf("claude turn 1 summary = %q", sum1)
	}
	if _, err := mgr.Send(ctx, clAgent.ID, control.SendRequest{Prompt: "Add pagination"}); err != nil {
		t.Fatal(err)
	}
	sum2 := waitDone(clAgent.ID)
	if !strings.Contains(sum2, "--resume claude-uuid-77") {
		t.Fatalf("claude turn 2 did not pass --resume claude-uuid-77: %q", sum2)
	}

	// 2. Test Codex runner!
	cxAgent, err := mgr.Spawn(ctx, control.SpawnSpec{
		Name:          "test-fixer",
		Runner:        "codex",
		Cwd:           ws,
		InitialPrompt: "Fix unit tests",
	})
	if err != nil {
		t.Fatalf("Spawn codex: %v", err)
	}
	cxSum := waitDone(cxAgent.ID)
	if !strings.Contains(cxSum, "Codex passed tests") {
		t.Fatalf("codex summary = %q", cxSum)
	}

	// 3. Test Antigravity Connect HTTP+JSON runner!
	agAgent, err := mgr.Spawn(ctx, control.SpawnSpec{
		Name:          "ui-architect",
		Runner:        "antigravity",
		Cwd:           ws,
		InitialPrompt: "Design settings drawer",
	})
	if err != nil {
		t.Fatalf("Spawn antigravity: %v", err)
	}
	agSum := waitDone(agAgent.ID)
	if !strings.Contains(agSum, "Antigravity refactored component cleanly") {
		t.Fatalf("antigravity summary = %q", agSum)
	}
}

func init() {
	if os.Getenv("AXON_FAKE_RUNNER_MODE") != "auto" {
		return
	}
	joined := strings.Join(os.Args, " ")
	if !strings.Contains(joined, "TestHelperFakeRunnerAuto") {
		return
	}
	if strings.Contains(joined, "--output-format stream-json") {
		fmt.Println(`{"type":"system","session_id":"claude-uuid-77"}`)
		fmt.Println(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit"}]}}`)
		res, _ := json.Marshal(map[string]any{
			"type":       "result",
			"session_id": "claude-uuid-77",
			"result":     "Claude built endpoint args=" + joined,
		})
		fmt.Println(string(res))
		os.Exit(0)
	}
	if strings.Contains(joined, "--full-auto") { // as the real one does since 0.179
		fmt.Fprintln(os.Stderr, "error: unexpected argument '--full-auto' found")
		os.Exit(2)
	}
	if strings.Contains(joined, "mcp list --json") {
		fmt.Println("[\n  {\"name\": \"shop\"}\n]")
		os.Exit(0)
	}
	if strings.Contains(joined, "sandbox_mode=") {
		fmt.Println(`{"type":"thread.started","thread_id":"codex-th-88"}`)
		fmt.Println(`{"type":"item.started","item":{"type":"command_execution"}}`)
		res, _ := json.Marshal(map[string]any{
			"type": "item.completed",
			"item": map[string]any{
				"type": "agent_message",
				"text": "Codex passed tests args=" + joined,
			},
		})
		fmt.Println(string(res))
		os.Exit(0)
	}
}

type stubAxonHandle struct{}

func (stubAxonHandle) PID() int { return 1001 }
func (stubAxonHandle) Step(context.Context, string, func(string)) (string, error) {
	return "axon ok", nil
}
func (stubAxonHandle) Configure(control.ConfigPatch) error { return nil }
func (stubAxonHandle) Close() error                        { return nil }
