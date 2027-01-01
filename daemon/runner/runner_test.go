package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/daemon/control"
)

// TestHelperFakeACPAgent is invoked as a subprocess by ACPDriver in
// TestUniversalRunnerBus_ClaudeCodexAntigravityAndAxon, speaking real ACP
// JSON-RPC 2.0 over stdin/stdout.
func TestHelperFakeACPAgent(t *testing.T) {
	if os.Getenv("AXON_FAKE_ACP_AGENT") != "1" {
		return
	}
	sessionID := "acp-sess-1"
	var rpc *acp.Conn
	rpc = acp.NewConn(os.Stdin, os.Stdout, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case acp.MethodInitialize:
			return map[string]any{
				"protocolVersion": 1,
				"agentInfo":       acp.Info{Name: "fake-acp", Version: "1.0"},
				"agentCapabilities": map[string]any{
					"loadSession": true,
				},
			}, nil
		case acp.MethodNew:
			return acp.Opened{SessionID: sessionID}, nil
		case acp.MethodLoad:
			var o acp.Open
			_ = json.Unmarshal(params, &o)
			if o.SessionID != "" {
				sessionID = o.SessionID
			}
			return acp.Opened{SessionID: sessionID}, nil
		case acp.MethodPrompt:
			var p acp.Prompt
			_ = json.Unmarshal(params, &p)
			prompt := ""
			if len(p.Prompt) > 0 {
				prompt = p.Prompt[0].Text
			}
			_ = rpc.Notify(acp.MethodUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update":    acp.Update{Kind: acp.UpdateTool, ToolCallID: "t1", Title: "Edit"},
			})
			_ = rpc.Notify(acp.MethodUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update":    acp.Update{Kind: acp.UpdateToolNews, ToolCallID: "t1", Status: "completed"},
			})
			_ = rpc.Notify(acp.MethodUpdate, map[string]any{
				"sessionId": p.SessionID,
				"update":    acp.Said(acp.UpdateAgent, "ACP done ("+p.SessionID+"): "+prompt),
			})
			return acp.Done{StopReason: acp.StopEndTurn}, nil
		case acp.MethodCancel, acp.MethodSetOption, acp.MethodClose:
			return struct{}{}, nil
		}
		return nil, acp.NoMethod(method)
	})
	_ = rpc.Serve(context.Background())
	os.Exit(0)
}

func TestUniversalRunnerBus_ClaudeCodexAntigravityAndAxon(t *testing.T) {
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_FAKE_ACP_AGENT", "1")
	ws := t.TempDir()

	claude := NewClaudeDriver(ws, May{})
	claude.Bin = selfExe
	claude.ExtraArgs = []string{"-test.run=^TestHelperFakeACPAgent$"}

	codex := NewCodexDriver(ws, May{})
	codex.Bin = selfExe
	codex.ExtraArgs = []string{"-test.run=^TestHelperFakeACPAgent$"}

	bus := NewBus("axon",
		claude,
		codex,
		NewAntigravityDriver(ws),
	)

	mgr := control.NewManager("zperson", bus.Factory())
	ctx := context.Background()
	defer mgr.Stop(ctx, "all")

	evs, _ := mgr.Subscribe(ctx)

	// 1. Spawn Claude via ACP and verify multi-turn session resume!
	cState, err := mgr.Spawn(ctx, home.SpawnSpec{
		Name:          "claude-ui",
		Runner:        "claude",
		Cwd:           ws,
		InitialPrompt: "Build pricing page",
	})
	if err != nil {
		t.Fatalf("spawn claude: %v", err)
	}
	waitRunnerEvent(t, evs, cState.ID, home.EventTurnDone, "ACP done (acp-sess-1): Build pricing page")

	// Send follow-up prompt on the same ACP session
	_, err = mgr.Send(ctx, cState.ID, home.SendRequest{Prompt: "Make CTA purple", Mode: home.ModeQueue})
	if err != nil {
		t.Fatalf("send claude follow-up: %v", err)
	}
	waitRunnerEvent(t, evs, cState.ID, home.EventTurnDone, "ACP done (acp-sess-1): Make CTA purple")

	// 2. Spawn Codex via ACP!
	xState, err := mgr.Spawn(ctx, home.SpawnSpec{
		Name:          "codex-api",
		Runner:        "codex",
		Cwd:           ws,
		InitialPrompt: "Add Go benchmarks",
	})
	if err != nil {
		t.Fatalf("spawn codex: %v", err)
	}
	waitRunnerEvent(t, evs, xState.ID, home.EventTurnDone, "ACP done (acp-sess-1): Add Go benchmarks")

	// Verify Bus.List reports all 3 registered runners cleanly
	infos := bus.List()
	if len(infos) != 3 {
		t.Fatalf("expected 3 runner infos, got %+v", infos)
	}
}

func waitRunnerEvent(t *testing.T, ch <-chan home.FleetEvent, agentID string, kind home.EventKind, wantSubstr string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.AgentID == agentID && ev.Kind == kind && strings.Contains(ev.Summary, wantSubstr) {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s on %s containing %q", kind, agentID, wantSubstr)
		}
	}
}

func TestNothingIsDownloadedWithoutAYes(t *testing.T) {
	bin := t.TempDir()
	name := "npx"
	if runtime.GOOS == "windows" {
		name = "npx.cmd"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("exit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("AXON_CLAUDE_ACP_BIN", "")

	if info := NewClaudeDriver(bin, May{}).Info(); info.Available || !strings.Contains(info.Detail, "npm install") {
		t.Errorf("with nobody to ask: %+v, want it unavailable and how to install it", info)
	}
	var asked string
	no := errors.New("you said no")
	d := NewClaudeDriver(bin, May{Fetch: func(_ context.Context, who, pkg string) error {
		asked = who + " " + pkg
		return no
	}})
	if info := d.Info(); asked != "" || !strings.Contains(info.Detail, "asks you") {
		t.Errorf("looking asked %q and showed %+v", asked, info)
	}
	if _, err := d.Open(context.Background(), home.SpawnSpec{}, ""); !errors.Is(err, no) {
		t.Errorf("Open = %v, want your no", err)
	}
	if asked != "Claude Code @zed-industries/claude-code-acp" {
		t.Errorf("asked %q", asked)
	}
}
