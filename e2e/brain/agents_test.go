package brain_test

import (
	"context"
	"encoding/json"
	"github.com/atakang7/axon/agents/voice/tools"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/acp/home"
	"github.com/atakang7/axon/daemon/control"
)

type stubWorker struct {
	mu      sync.Mutex
	prompts []string
}

func (s *stubWorker) PID() int { return 9901 }
func (s *stubWorker) Step(_ context.Context, prompt string, _ func(string)) (string, error) {
	s.mu.Lock()
	s.prompts = append(s.prompts, prompt)
	s.mu.Unlock()
	return "done: " + prompt, nil
}
func (s *stubWorker) Interrupt() bool                  { return true }
func (s *stubWorker) Configure(home.ConfigPatch) error { return nil }
func (s *stubWorker) Close() error                     { return nil }

func TestCoordinator_FleetAgentsAndCodeSessions(t *testing.T) {
	var worker *stubWorker
	mgr := control.NewManager("zperson", func(_ context.Context, _ home.SpawnSpec, _ string) (control.WorkerHandle, error) {
		worker = &stubWorker{}
		return worker, nil
	})
	defer mgr.Stop(context.Background(), "all")

	projRoot := t.TempDir()

	// Seed a real temporary git repo.
	repoDir := filepath.Join(projRoot, "standard-ui")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("git"); err == nil {
		cmd := exec.Command("git", "init", "-b", "main")
		cmd.Dir = repoDir
		_ = cmd.Run()
	} else {
		_ = os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755)
		_ = os.WriteFile(filepath.Join(repoDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	}
	_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Standard UI\n"), 0o644)

	// The daemon, with one agent in a window.
	const agentPID = 4321
	machine := http.NewServeMux()
	machine.HandleFunc("GET /agents", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "here:4321", "pid": agentPID, "name": "standard-ui", "updated_at": time.Now()}})
	})
	machine.HandleFunc("POST /agents/{id}/cmd", func(w http.ResponseWriter, r *http.Request) {
		var cmd struct{ Text string }
		_ = json.NewDecoder(r.Body).Decode(&cmd)
		_ = json.NewEncoder(w).Encode(map[string]string{"reply": r.PathValue("id") + " heard: " + cmd.Text})
	})
	daemon := httptest.NewServer(machine)
	defer daemon.Close()

	coord := &tools.Coordinator{
		Local:    mgr,
		Sessions: tools.NewSessionBridge(daemon.URL, daemon.Client(), projRoot),
	}

	ctx := context.Background()

	// 1. Spawn a managed fleet worker and steer it.
	outSpawn, recSpawn := coord.Execute(ctx, "fleet_agents", `{"action":"spawn","name":"vlog","project":"vlog","prompt":"Build Render-style blog"}`)
	if !strings.Contains(outSpawn, "zperson:w1") || !strings.Contains(recSpawn, "spawned zperson:w1") {
		t.Fatalf("spawn unexpected: out=%s rec=%s", outSpawn, recSpawn)
	}

	_, _ = coord.Execute(ctx, "fleet_agents", `{"action":"steer","agent_id":"vlog","prompt":"Switch accent to electric indigo"}`)
	deadline := time.Now().Add(2 * time.Second)
	gotRevision := false
	for time.Now().Before(deadline) {
		worker.mu.Lock()
		for _, p := range worker.prompts {
			if strings.Contains(p, "Switch accent to electric indigo") {
				gotRevision = true
			}
		}
		worker.mu.Unlock()
		if gotRevision {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !gotRevision {
		t.Fatalf("worker did not receive steered prompt: %+v", worker.prompts)
	}

	// 2. Discover & inspect external/TUI code sessions, message Axon through the daemon, and write repo handoff.
	targetID := "here:4321"
	outSess, _ := coord.Execute(ctx, "code_sessions", `{"action":"list"}`)
	if !strings.Contains(outSess, targetID) || !strings.Contains(outSess, "standard-ui") {
		t.Fatalf("code_sessions list missing TUI or repo: %s", outSess)
	}

	outInsp, _ := coord.Execute(ctx, "code_sessions", `{"action":"inspect","target":"standard-ui"}`)
	if !strings.Contains(outInsp, "standard-ui") {
		t.Fatalf("code_sessions inspect failed: %s", outInsp)
	}

	outMsgTUI, _ := coord.Execute(ctx, "code_sessions", `{"action":"message","target":"`+targetID+`","prompt":"Run tests now"}`)
	if !strings.Contains(outMsgTUI, "axon_acp") || !strings.Contains(outMsgTUI, "4321 heard: Run tests now") {
		t.Fatalf("TUI ACP message failed: %s", outMsgTUI)
	}

	outHandoff, _ := coord.Execute(ctx, "code_sessions", `{"action":"message","target":"standard-ui","prompt":"Polish mobile drawer","driver":"handoff"}`)
	if !strings.Contains(outHandoff, "workspace_handoff") {
		t.Fatalf("workspace handoff failed: %s", outHandoff)
	}
}
