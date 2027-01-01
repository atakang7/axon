package chat

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
)

// TestHelperACPServer acts as a lightweight fake ACP agent over stdio when
// invoked by the test binary with AXON_TEST_ACP_HELPER=1.
func TestHelperACPServer(t *testing.T) {
	if os.Getenv("AXON_TEST_ACP_HELPER") != "1" {
		return
	}
	var conn *acp.Conn
	conn = acp.NewConn(os.Stdin, os.Stdout, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case acp.MethodInitialize:
			return map[string]any{
				"protocolVersion": 1,
				"agentInfo":       acp.Info{Name: "fake-coder", Title: "Fake Coder", Version: "1.0"},
				"agentCapabilities": map[string]any{
					"loadSession":         true,
					"sessionCapabilities": map[string]any{"list": map[string]any{}},
				},
			}, nil
		case acp.MethodList:
			return map[string]any{
				"sessions": []acp.Session{
					{ID: "sess-old-1", Cwd: "/tmp/proj", Title: "Previous Terminal Session", UpdatedAt: "2027-01-01T12:00:00Z"},
				},
			}, nil
		case acp.MethodNew:
			return acp.Opened{SessionID: "sess-new-1"}, nil
		case acp.MethodLoad:
			var o acp.Open
			_ = json.Unmarshal(params, &o)
			// Replay prior conversation history before returning from session/load.
			_ = conn.Notify(acp.MethodUpdate, map[string]any{
				"sessionId": o.SessionID,
				"update":    acp.Said(acp.UpdateUser, "from terminal"),
			})
			_ = conn.Notify(acp.MethodUpdate, map[string]any{
				"sessionId": o.SessionID,
				"update":    acp.Said(acp.UpdateAgent, "replayed answer"),
			})
			return acp.Opened{SessionID: o.SessionID}, nil
		case acp.MethodPrompt:
			var p acp.Prompt
			_ = json.Unmarshal(params, &p)
			return acp.Later(func() (any, error) {
				_ = conn.Notify(acp.MethodUpdate, map[string]any{
					"sessionId": p.SessionID,
					"update":    acp.Said(acp.UpdateThought, "checking files"),
				})
				_ = conn.Notify(acp.MethodUpdate, map[string]any{
					"sessionId": p.SessionID,
					"update": acp.Update{
						Kind:       acp.UpdateTool,
						ToolCallID: "tc-1",
						Title:      "read README.md",
						Status:     "in_progress",
						RawInput:   json.RawMessage(`{"path":"README.md"}`),
					},
				})
				_ = conn.Notify(acp.MethodUpdate, map[string]any{
					"sessionId": p.SessionID,
					"update": acp.Update{
						Kind:       acp.UpdateToolNews,
						ToolCallID: "tc-1",
						Status:     "completed",
						RawOutput:  json.RawMessage(`"ok"`),
					},
				})
				_ = conn.Notify(acp.MethodUpdate, map[string]any{
					"sessionId": p.SessionID,
					"update":    acp.Said(acp.UpdateAgent, "All set."),
				})
				return acp.Done{StopReason: acp.StopEndTurn}, nil
			}), nil
		case acp.MethodCancel:
			return nil, nil
		}
		return nil, acp.NoMethod(method)
	})
	_ = conn.Serve(context.Background())
	os.Exit(0)
}

func TestManagerStartStreamAndReopenSession(t *testing.T) {
	if os.Getenv("AXON_TEST_ACP_HELPER") == "1" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	doneCh := make(chan Event, 4)
	mgr := NewManager(exe, func(ev Event) {
		if ev.Type == "done" {
			doneCh <- ev
		}
	})
	mgr.ExtraEnv = []string{"AXON_TEST_ACP_HELPER=1"}
	mgr.baseArgs = []string{"-test.run=^TestHelperACPServer$"}
	defer mgr.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. List saved sessions (from Terminal, VS Code, Mobile).
	sessions, err := mgr.ListSessions(ctx, "")
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 || sessions[0].ID != "sess-old-1" {
		t.Fatalf("unexpected sessions: %+v", sessions)
	}

	// 2. Open a new session and stream thought + tool call + agent text.
	st, err := mgr.Open(ctx, OpenRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("Open(new): %v", err)
	}
	if st.SessionID != "sess-new-1" || st.AgentName != "Fake Coder" {
		t.Fatalf("unexpected opened state: %+v", st)
	}
	if err := mgr.SendPrompt(st.ConnID, "check README"); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}
	select {
	case ev := <-doneCh:
		if ev.Reason != acp.StopEndTurn || ev.State == nil {
			t.Fatalf("unexpected done event: %+v", ev)
		}
		var sawThought, sawTool, sawAgent bool
		for _, m := range ev.State.Messages {
			switch m.Role {
			case "thought":
				if m.Text == "checking files" {
					sawThought = true
				}
			case "tool":
				if m.Tool != nil && m.Tool.Title == "read README.md" && m.Tool.Status == "completed" && m.Tool.Output == "ok" {
					sawTool = true
				}
			case "agent":
				if m.Text == "All set." {
					sawAgent = true
				}
			}
		}
		if !sawThought || !sawTool || !sawAgent {
			t.Fatalf("missing streamed parts: thought=%v tool=%v agent=%v msgs=%+v", sawThought, sawTool, sawAgent, ev.State.Messages)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for prompt completion")
	}

	// 3. Reopen an existing session via session/load and verify replayed history.
	reopened, err := mgr.Open(ctx, OpenRequest{Cwd: t.TempDir(), SessionID: "sess-old-1"})
	if err != nil {
		t.Fatalf("Open(load): %v", err)
	}
	if len(reopened.Messages) != 2 || reopened.Messages[0].Text != "from terminal" || reopened.Messages[1].Text != "replayed answer" {
		t.Fatalf("replayed history mismatch: %+v", reopened.Messages)
	}
}
