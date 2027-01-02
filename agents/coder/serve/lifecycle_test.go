package serve

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/agents/coder/config"
	"github.com/atakang7/axon/agents/coder/host"
	axon "github.com/atakang7/axon/runtime"
)

type acpTestModel struct {
	fn func(ctx context.Context, req axon.Request) (*axon.Msg, error)
}

func (m acpTestModel) Complete(ctx context.Context, req axon.Request) (*axon.Msg, error) {
	return m.fn(ctx, req)
}

func TestACPIntegrationLifecycleAndCancel(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("APPDATA", tmp)
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "local"))
	t.Setenv("PATH", tmp) // no Node or Chrome of this machine

	workDir := filepath.Join(tmp, "workspace")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	startedSlow := make(chan struct{}, 1)
	model := acpTestModel{fn: func(ctx context.Context, req axon.Request) (*axon.Msg, error) {
		last := req.Messages[len(req.Messages)-1].Content
		if strings.Contains(last, "slow") {
			select {
			case startedSlow <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if req.Stream.Token != nil {
			req.Stream.Token("hello ")
			req.Stream.Token("acp")
		}
		return &axon.Msg{Role: "assistant", Content: "hello acp"}, nil
	}}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.Config{
		Provider:     "openrouter",
		ModelName:    "test/model",
		SystemPrompt: "You are a test ACP agent.",
	}
	settings := axon.DefaultSettings()
	settings.Session.DataDir = filepath.Join(tmp, "sessions")

	var serverErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer outW.Close()
		srv := New(ctx, host.Launch{Cfg: cfg, Settings: settings, Model: model})
		serverErr = srv.Serve(struct {
			io.Reader
			io.Writer
		}{inR, outW})
		srv.Close()
	}()

	// Collect all JSON lines emitted by ACP server
	lines := make(chan map[string]any, 64)
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var obj map[string]any
			if json.Unmarshal(sc.Bytes(), &obj) == nil {
				lines <- obj
			}
		}
		close(lines)
	}()

	send := func(line string) {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatalf("write to ACP stdin: %v", err)
		}
	}
	waitResp := func(id float64) map[string]any {
		t.Helper()
		deadline := time.After(30 * time.Second)
		for {
			select {
			case msg, ok := <-lines:
				if !ok {
					t.Fatalf("ACP stdout closed while waiting for id=%v", id)
				}
				if gotID, ok := msg["id"].(float64); ok && gotID == id {
					return msg
				}
			case <-deadline:
				t.Fatalf("timed out waiting for ACP response id=%v", id)
			}
		}
	}

	// 1. Malformed JSON -> -32700 parse error
	send(`{bad json`)
	select {
	case msg := <-lines:
		errObj, _ := msg["error"].(map[string]any)
		if errObj == nil || errObj["code"].(float64) != -32700 {
			t.Fatalf("expected -32700 parse error, got %+v", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for parse error")
	}

	// 2. initialize & authenticate
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	r1 := waitResp(1)
	if r1["error"] != nil {
		t.Fatalf("initialize error: %+v", r1)
	}

	send(`{"jsonrpc":"2.0","id":2,"method":"authenticate","params":{}}`)
	r2 := waitResp(2)
	if r2["error"] != nil {
		t.Fatalf("authenticate error: %+v", r2)
	}

	// 3. Unknown method -> -32601
	send(`{"jsonrpc":"2.0","id":3,"method":"does/not/exist"}`)
	r3 := waitResp(3)
	if errObj, _ := r3["error"].(map[string]any); errObj == nil || errObj["code"].(float64) != -32601 {
		t.Fatalf("expected -32601, got %+v", r3)
	}

	// 4. session/new with explicit cwd
	cwdJSON, _ := json.Marshal(workDir)
	send(`{"jsonrpc":"2.0","id":4,"method":"session/new","params":{"cwd":` + string(cwdJSON) + `}}`)
	r4 := waitResp(4)
	if r4["error"] != nil {
		t.Fatalf("session/new error: %+v", r4)
	}
	sid := r4["result"].(map[string]any)["sessionId"].(string)

	// 5. session/new with omitted params succeeds
	send(`{"jsonrpc":"2.0","id":5,"method":"session/new"}`)
	r5 := waitResp(5)
	if r5["error"] != nil {
		t.Fatalf("session/new without params error: %+v", r5)
	}
	sid2 := r5["result"].(map[string]any)["sessionId"].(string)

	// 6. session/prompt completes with end_turn
	send(`{"jsonrpc":"2.0","id":6,"method":"session/prompt","params":{"sessionId":"` + sid + `","prompt":[{"type":"text","text":"say hi"}]}}`)
	r6 := waitResp(6)
	if r6["error"] != nil {
		t.Fatalf("session/prompt error: %+v", r6)
	}
	if stopReason := r6["result"].(map[string]any)["stopReason"]; stopReason != "end_turn" {
		t.Fatalf("stopReason = %v, want end_turn", stopReason)
	}

	// 7. Concurrent session/cancel during slow prompt
	send(`{"jsonrpc":"2.0","id":7,"method":"session/prompt","params":{"sessionId":"` + sid + `","prompt":[{"type":"text","text":"slow task"}]}}`)
	select {
	case <-startedSlow:
	case <-time.After(3 * time.Second):
		t.Fatal("slow prompt never reached model")
	}
	send(`{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"` + sid + `"}}`)
	r7 := waitResp(7)
	if r7["error"] != nil {
		t.Fatalf("cancelled prompt returned rpc error: %+v", r7)
	}
	if stopReason := r7["result"].(map[string]any)["stopReason"]; stopReason != "cancelled" {
		t.Fatalf("cancelled stopReason = %v, want cancelled", stopReason)
	}

	// 8. session/close cleans up both sessions
	send(`{"jsonrpc":"2.0","id":8,"method":"session/close","params":{"sessionId":"` + sid + `"}}`)
	_ = waitResp(8)
	send(`{"jsonrpc":"2.0","id":9,"method":"session/close","params":{"sessionId":"` + sid2 + `"}}`)
	_ = waitResp(9)

	_ = inW.Close()
	wg.Wait()
	if serverErr != nil {
		t.Fatalf("the server returned error: %v", serverErr)
	}
}
