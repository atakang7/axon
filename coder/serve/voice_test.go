package serve

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/coder/host"
	axon "github.com/atakang7/axon/v2/runtime"
)

func TestWatchVoiceAnswersActiveSession(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("APPDATA", tmp)
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "local"))
	t.Setenv("PATH", tmp)

	workDir := filepath.Join(tmp, "workspace")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	model := acpTestModel{fn: func(_ context.Context, req axon.Request) (*axon.Msg, error) {
		last := req.Messages[len(req.Messages)-1].Content
		return &axon.Msg{Role: "assistant", Content: "heard: " + last}, nil
	}}

	cfg := config.Config{
		Provider:     "openrouter",
		ModelName:    "test/model",
		SystemPrompt: "You are a test agent.",
	}
	settings := axon.DefaultSettings()
	settings.Session.DataDir = filepath.Join(tmp, "sessions")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := New(ctx, host.Launch{Cfg: cfg, Settings: settings, Model: model, Cwd: workDir})
	srv.WatchVoice()
	defer srv.Close()

	here, there := net.Pipe()
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = srv.Serve(there)
	}()

	gotUser := make(chan string, 4)
	agent, err := acp.Dial(ctx, here, acp.Window{
		Info: acp.Info{Name: "test-window", Version: "0"},
		Meta: json.RawMessage(`{"axon":{}}`),
		Update: func(_ string, u acp.Update) {
			if u.Kind == acp.UpdateUser {
				gotUser <- u.Text()
			}
		},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	var opened acp.Opened
	if err := agent.Call(ctx, acp.MethodNew, acp.Open{Cwd: workDir, MCPServers: []acp.MCPServer{}}, &opened); err != nil {
		t.Fatalf("session/new: %v", err)
	}

	presencePath := host.InboxPath(os.Getpid(), ".json")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(presencePath); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(presencePath); err != nil {
		t.Fatalf("presence file %s not created: %v", presencePath, err)
	}

	replyPath := filepath.Join(tmp, "reply.txt")
	reqBytes, _ := json.Marshal(host.VoiceRequest{Text: "check status", Reply: replyPath})
	if err := os.WriteFile(host.InboxPath(os.Getpid(), ".in.json"), reqBytes, 0o600); err != nil {
		t.Fatalf("write voice request: %v", err)
	}

	deadline = time.Now().Add(5 * time.Second)
	var reply []byte
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(replyPath); err == nil {
			reply = data
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(string(reply), "heard: check status") {
		t.Fatalf("voice reply = %q, want to contain %q", string(reply), "heard: check status")
	}

	select {
	case text := <-gotUser:
		if text != "check status" {
			t.Fatalf("window got user message %q, want %q", text, "check status")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("window did not receive user message from voice request")
	}

	go agent.Hangup()
	<-served
}
