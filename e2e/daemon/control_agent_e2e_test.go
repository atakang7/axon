package daemon_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/acp/home"
	"github.com/atakang7/axon/daemon"
	"github.com/atakang7/axon/daemon/control"
	"github.com/atakang7/axon/daemon/trust"
	axon "github.com/atakang7/axon/runtime"
)

// realAgentHandle adapts a real *axon.Agent to control.WorkerHandle so the
// stateful ControlPlane can drive full multi-tool Axon loops end-to-end.
type realAgentHandle struct {
	agent      *axon.Agent
	mu         sync.Mutex
	stepCancel context.CancelFunc
}

func (h *realAgentHandle) PID() int { return os.Getpid() }

func (h *realAgentHandle) Step(ctx context.Context, prompt string, _ func(name string)) (string, error) {
	sctx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	h.stepCancel = cancel
	h.mu.Unlock()
	defer func() {
		cancel()
		h.mu.Lock()
		h.stepCancel = nil
		h.mu.Unlock()
	}()
	res, err := h.agent.Step(sctx, prompt)
	if errors.Is(err, axon.ErrInterrupted) || errors.Is(err, context.Canceled) {
		return "", context.Canceled
	}
	return res.Assistant, err
}

func (h *realAgentHandle) Interrupt() bool {
	h.mu.Lock()
	c := h.stepCancel
	h.mu.Unlock()
	if c != nil {
		c()
	}
	return h.agent.Interrupt() || c != nil
}

func (h *realAgentHandle) Configure(patch home.ConfigPatch) error {
	if patch.ContextLimit != nil {
		h.agent.SetContextLimit(*patch.ContextLimit)
	}
	return nil
}

func (h *realAgentHandle) Close() error { return h.agent.Close() }

// scriptedModel drives real built-in tools (write_file, read_file, bash) and
// supports slow steps to test mid-flight steering/interrupts on a real Agent.
type e2eScriptedModel struct {
	mu       sync.Mutex
	calls    int
	slowStep bool
	requests []axon.Request
}

func (m *e2eScriptedModel) Complete(ctx context.Context, req axon.Request) (*axon.Msg, error) {
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.requests = append(m.requests, req)
	slow := m.slowStep
	m.mu.Unlock()

	last := req.Messages[len(req.Messages)-1]
	for i := len(req.Messages) - 1; i >= 0; i-- {
		c := strings.TrimSpace(req.Messages[i].Content)
		if strings.Contains(c, "[clock:") || strings.Contains(c, "[change]") {
			continue
		}
		last = req.Messages[i]
		break
	}
	// Slow turn: wait for interrupt when asked for "slow-task".
	if slow && last.Role == "user" && strings.Contains(last.Content, "slow-task") {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return &axon.Msg{Role: "assistant", Content: "slow finished"}, nil
		}
	}
	// Multi-tool task: write_file -> read_file -> done.
	if last.Role == "user" && strings.Contains(last.Content, "create hello.txt") {
		args, _ := json.Marshal(map[string]any{"path": "hello.txt", "content": "hello from e2e\n"})
		return &axon.Msg{
			Role: "assistant",
			ToolCalls: []axon.ToolCall{{
				ID:   "tc-write",
				Type: "function",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{Name: "write_file", Arguments: string(args)},
			}},
		}, nil
	}
	if last.Role == "tool" && last.ToolCallID == "tc-write" {
		args, _ := json.Marshal(map[string]any{"path": "hello.txt"})
		return &axon.Msg{
			Role: "assistant",
			ToolCalls: []axon.ToolCall{{
				ID:   "tc-read",
				Type: "function",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{Name: "read_file", Arguments: string(args)},
			}},
		}, nil
	}
	if last.Role == "tool" && last.ToolCallID == "tc-read" {
		return &axon.Msg{Role: "assistant", Content: "Verified hello.txt on disk: " + strings.TrimSpace(last.Content)}, nil
	}
	return &axon.Msg{Role: "assistant", Content: "Handled: " + last.Content + " (call #" + string(rune('0'+n%10)) + ")"}, nil
}

type envHandlerRT struct {
	t *testing.T
	d *daemon.Daemon
}

func (rt envHandlerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r.RemoteAddr = "127.0.0.1:50000"
	rec := httptest.NewRecorder()
	st := &tls.ConnectionState{}
	for _, der := range rt.d.Keys.Self.Cert.Certificate {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			rt.t.Fatal(err)
		}
		st.PeerCertificates = append(st.PeerCertificates, c)
	}
	r.TLS = st
	rt.d.Handler().ServeHTTP(rec, r)
	return rec.Result(), nil
}

func TestE2E_RealAxonAgentThroughControlPlaneAndEnvDaemon(t *testing.T) {
	wsDir := t.TempDir()
	dataDir := t.TempDir()
	var modelSeq atomic.Int32
	models := map[string]*e2eScriptedModel{}
	var mMu sync.Mutex

	mgr := control.NewManager("zperson", func(_ context.Context, spec home.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
		sm := &e2eScriptedModel{slowStep: true}
		mMu.Lock()
		models[sessionID] = sm
		mMu.Unlock()

		st := axon.DefaultSettings()
		st.Session.DataDir = filepath.Join(dataDir, sessionID)
		st.Memory.Disable = true
		st.Goals.DisableNudges = true
		st.Model.ExcludeReasoning = spec.NoReasoning

		ag, err := axon.New(axon.Config{
			Model:        sm,
			SystemPrompt: "You are a concise test agent.",
			Builtins:     axon.AllBuiltins(),
			Cwd:          spec.Cwd,
			Settings:     st,
		})
		if err != nil {
			return nil, err
		}
		modelSeq.Add(1)
		return &realAgentHandle{agent: ag}, nil
	})
	defer mgr.Stop(context.Background(), "all")

	keys, err := trust.Open(t.TempDir(), "zperson")
	if err != nil {
		t.Fatal(err)
	}
	here := &daemon.Daemon{Keys: keys, Name: "zperson", Folder: wsDir, Control: mgr}
	cp := &home.FleetClient{
		BaseURL: "http://127.0.0.1:19336",
		HTTP:    &http.Client{Transport: envHandlerRT{t, here}},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	events, err := mgr.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Spawn a real Axon agent on a slow task.
	st, err := cp.Spawn(ctx, home.SpawnSpec{
		Name:          "real-worker",
		Cwd:           wsDir,
		Fresh:         true,
		NoReasoning:   true,
		InitialPrompt: "slow-task hang here",
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	// Wait for slow turn to start.
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Kind == home.EventTurnStarted && ev.AgentID == st.ID {
				goto steerNow
			}
		case <-deadline:
			t.Fatal("timed out waiting for slow turn start")
		}
	}

steerNow:
	// 2. Mid-flight STEER interrupts the slow real Agent and executes real write_file -> read_file!
	res, err := cp.Send(ctx, st.ID, home.SendRequest{
		Prompt: "create hello.txt and verify it",
		Mode:   home.ModeSteer,
	})
	if err != nil || !res.Interrupted {
		t.Fatalf("Send steer = (%+v, %v), want Interrupted=true", res, err)
	}

	// 3. Wait for real multi-tool turn_done and verify hello.txt was actually written to disk!
	deadline = time.After(5 * time.Second)
	var doneEv home.FleetEvent
	for {
		select {
		case ev := <-events:
			if ev.Kind == home.EventTurnDone && ev.AgentID == st.ID {
				doneEv = ev
				goto checkDisk
			}
		case <-deadline:
			t.Fatal("timed out waiting for real agent turn_done")
		}
	}

checkDisk:
	if !strings.Contains(doneEv.Summary, "hello from e2e") {
		t.Fatalf("unexpected real agent summary: %q", doneEv.Summary)
	}
	diskBytes, err := os.ReadFile(filepath.Join(wsDir, "hello.txt"))
	if err != nil || strings.TrimSpace(string(diskBytes)) != "hello from e2e" {
		t.Fatalf("hello.txt on disk = (%q, %v)", string(diskBytes), err)
	}

	// 4. Stop all and confirm clean teardown.
	if err := cp.Stop(ctx, "all"); err != nil {
		t.Fatalf("Stop(all): %v", err)
	}
	list, err := cp.List(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("List after Stop(all) = (%d, %v)", len(list), err)
	}
}
