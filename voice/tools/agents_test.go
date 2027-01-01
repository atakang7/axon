package tools

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/control"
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
func (s *stubWorker) Interrupt() bool                     { return true }
func (s *stubWorker) Configure(control.ConfigPatch) error { return nil }
func (s *stubWorker) Close() error                        { return nil }

func TestCoordinator_FleetAgentsAndCodeSessions(t *testing.T) {
	var worker *stubWorker
	mgr := control.NewManager("zperson", func(_ context.Context, _ control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		worker = &stubWorker{}
		return worker, nil
	})
	defer mgr.Stop(context.Background(), "all")

	voiceDir := t.TempDir()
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

	// Start a fake ACP socket server on an isolated short temp dir (AF_UNIX path limit is 108 bytes).
	tmpDoors, err := os.MkdirTemp("", "ax")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDoors) })
	t.Setenv("TMPDIR", tmpDoors)
	t.Setenv("TEMP", tmpDoors)
	t.Setenv("TMP", tmpDoors)
	fakePID := os.Getpid()
	door, err := acp.DoorPath(fakePID)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(door)
	ln, err := net.Listen("unix", door)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(door)
	}()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var rpc *acp.Conn
				rpc = acp.NewConn(conn, conn, func(_ context.Context, method string, params json.RawMessage) (any, error) {
					switch method {
					case acp.MethodInitialize:
						return map[string]any{"protocolVersion": 1, "agentInfo": acp.Info{Name: "test"}}, nil
					case acp.MethodPrompt:
						var p acp.Prompt
						_ = json.Unmarshal(params, &p)
						_ = rpc.Notify(acp.MethodUpdate, map[string]any{
							"sessionId": p.SessionID,
							"update":    acp.Said(acp.UpdateAgent, "acp-reply: "+p.Prompt[0].Text),
						})
						return acp.Done{StopReason: acp.StopEndTurn}, nil
					}
					return struct{}{}, nil
				})
				_ = rpc.Serve(context.Background())
			}(c)
		}
	}()

	coord := &Coordinator{
		Local:    mgr,
		Sessions: NewSessionBridge("", nil, voiceDir, projRoot),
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

	// 2. Discover & inspect external/TUI code sessions, message Axon over ACP socket, and write repo handoff.
	targetID := "tui-" + strconv.Itoa(fakePID)
	outSess, _ := coord.Execute(ctx, "code_sessions", `{"action":"list"}`)
	if !strings.Contains(outSess, targetID) || !strings.Contains(outSess, "standard-ui") {
		t.Fatalf("code_sessions list missing TUI or repo: %s", outSess)
	}

	outInsp, _ := coord.Execute(ctx, "code_sessions", `{"action":"inspect","target":"standard-ui"}`)
	if !strings.Contains(outInsp, "standard-ui") {
		t.Fatalf("code_sessions inspect failed: %s", outInsp)
	}

	outMsgTUI, _ := coord.Execute(ctx, "code_sessions", `{"action":"message","target":"`+targetID+`","prompt":"Run tests now"}`)
	if !strings.Contains(outMsgTUI, "axon_acp") || !strings.Contains(outMsgTUI, "acp-reply: Run tests now") {
		t.Fatalf("TUI ACP message failed: %s", outMsgTUI)
	}

	outHandoff, _ := coord.Execute(ctx, "code_sessions", `{"action":"message","target":"standard-ui","prompt":"Polish mobile drawer","driver":"handoff"}`)
	if !strings.Contains(outHandoff, "workspace_handoff") {
		t.Fatalf("workspace handoff failed: %s", outHandoff)
	}
}
