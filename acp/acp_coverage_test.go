package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	axon "github.com/atakang7/axon/v2/runtime"
)

func newTestACPServer(t *testing.T, e *hosttest.Env, out *bytes.Buffer) *acpServer {
	t.Helper()
	cfg, settings := hosttest.Settings(t, e)
	model, err := settings.NewClient("fake", "m1")
	if err != nil {
		t.Fatal(err)
	}
	s := &acpServer{Launch: host.Launch{Cfg: cfg, Settings: settings, Model: model}, sessions: map[string]*acpSession{}}
	if out != nil {
		s.out = out
	}
	return s
}

func TestACPEventSinkMapsEveryEventKind(t *testing.T) {
	var out bytes.Buffer
	s := &acpServer{out: &out}
	sess := &acpSession{}
	sink := s.eventSink("sid", sess)
	ctx := context.Background()
	tool := &axon.ToolEvent{ID: "t1", Name: "read", Args: json.RawMessage(`{"path":"x"}`), Result: "body"}
	badArgs := &axon.ToolEvent{ID: "t2", Name: "read", Args: json.RawMessage(`{`)}
	for _, e := range []axon.Event{
		{Kind: axon.KindToken},                       // empty: dropped
		{Kind: axon.KindAssistantEnd, Text: "final"}, // not streamed yet: sent
		{Kind: axon.KindToken, Text: "hi"},           // streamed
		{Kind: axon.KindAssistantEnd, Text: "final"}, // already streamed: dropped
		{Kind: axon.KindAssistantEnd},                // empty: dropped
		{Kind: axon.KindReasoning},                   // empty: dropped
		{Kind: axon.KindReasoning, Text: "think"},
		{Kind: axon.KindToolCall}, // no tool: dropped
		{Kind: axon.KindToolCall, Tool: tool},
		{Kind: axon.KindToolCall, Tool: badArgs},
		{Kind: axon.KindToolCall, Tool: &axon.ToolEvent{ID: "t3"}},
		{Kind: axon.KindToolResult},
		{Kind: axon.KindToolResult, Tool: tool},
		{Kind: axon.KindToolError},
		{Kind: axon.KindToolError, Tool: tool},
		{Kind: axon.KindToolError, Tool: tool, Err: errors.New("boom")},
		{Kind: axon.KindInfo, Text: "ignored"},
	} {
		sink(ctx, e)
	}
	var kinds []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m struct {
			Params struct {
				Update map[string]any `json:"update"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		u := m.Params.Update
		k := u["sessionUpdate"].(string)
		if raw, ok := u["rawInput"].(string); ok {
			k += ":" + raw
		}
		if raw, ok := u["rawOutput"].(string); ok {
			k += ":" + raw
		}
		kinds = append(kinds, k)
	}
	want := []string{"agent_message_chunk", "agent_message_chunk", "agent_thought_chunk",
		"tool_call", "tool_call:{", "tool_call", "tool_call_update:body", "tool_call_update:tool failed", "tool_call_update:boom"}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Errorf("updates = %v\nwant      %v", kinds, want)
	}
}

func TestACPHandleErrors(t *testing.T) {
	e := hosttest.New(t)
	s := newTestACPServer(t, e, &bytes.Buffer{})
	ctx := context.Background()
	req := func(method, params string) acpRequest {
		return acpRequest{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: method, Params: json.RawMessage(params)}
	}
	code := func(method, params string) int {
		_, err := s.handle(ctx, req(method, params))
		if err == nil {
			return 0
		}
		return err.Code
	}
	if c := code("session/new", `[1]`); c != -32602 {
		t.Errorf("bad new params = %d", c)
	}
	if c := code("session/new", `{"cwd":"`+filepath.ToSlash(filepath.Join(e.Root, "nope"))+`"}`); c != -32602 {
		t.Errorf("bad cwd = %d", c)
	}
	if c := code("session/close", `[1]`); c != -32602 {
		t.Errorf("bad close params = %d", c)
	}
	if c := code("session/set_mode", `{}`); c != 0 {
		t.Errorf("set_mode = %d", c)
	}
	if c := code("session/prompt", `[1]`); c != -32602 {
		t.Errorf("bad prompt params = %d", c)
	}

	s.Cfg.MCPServers = []config.MCPServer{{Command: filepath.Join(e.Root, "nope")}}
	if c := code("session/new", `null`); c != -32603 {
		t.Errorf("agent start failure = %d", c)
	}
}

func TestACPPromptReportsModelFailure(t *testing.T) {
	e := hosttest.New(t)
	e.LLM.Srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusBadRequest)
	})
	s := newTestACPServer(t, e, &bytes.Buffer{})
	defer s.close()
	ctx := context.Background()
	res, rpcErr := s.handle(ctx, acpRequest{Method: "session/new", Params: json.RawMessage(`{}`)})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	sid := res.(map[string]any)["sessionId"].(string)
	_, rpcErr = s.handle(ctx, acpRequest{Method: "session/prompt", Params: json.RawMessage(`{"sessionId":"` + sid + `","prompt":[{"type":"text","text":"hi"}]}`)})
	if rpcErr == nil || rpcErr.Code != -32603 {
		t.Errorf("model failure = %v", rpcErr)
	}
	// Cancelling a session with no turn running only interrupts it.
	s.handleNotification(acpRequest{Method: "session/cancel", Params: json.RawMessage(`{"sessionId":"` + sid + `"}`)})
	s.handleNotification(acpRequest{Method: "session/cancel", Params: json.RawMessage(`[1]`)})
}

func TestACPServeLoopEdges(t *testing.T) {
	e := hosttest.New(t)
	cfg, settings := hosttest.Settings(t, e)
	model, _ := settings.NewClient("fake", "m1")

	// A cancelled context ends the loop at the next line.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	if err := runACPWithIO(ctx, strings.NewReader("{}\n"), &out, host.Launch{Cfg: cfg, Settings: settings, Model: model}); err != nil {
		t.Errorf("cancelled loop = %v", err)
	}

	// A read error is reported.
	if err := runACPWithIO(context.Background(), iotest.ErrReader(errors.New("pipe")), &out, host.Launch{Cfg: cfg, Settings: settings, Model: model}); err == nil || !strings.Contains(err.Error(), "acp stdin") {
		t.Errorf("read error = %v", err)
	}

	// Sessions still open at EOF are closed.
	in := `{"jsonrpc":"2.0","id":1,"method":"session/new","params":{}}` + "\n"
	out.Reset()
	if err := runACPWithIO(context.Background(), strings.NewReader(in), &out, host.Launch{Cfg: cfg, Settings: settings, Model: model}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "sessionId") {
		t.Errorf("out = %s", out.String())
	}
}

func TestACPWriteDefaultsToStdout(t *testing.T) {
	stdout, _ := hosttest.Output(t, func() {
		_ = (&acpServer{}).write(map[string]int{"a": 1})
	})
	if !strings.Contains(stdout, `"a":1`) {
		t.Errorf("stdout = %q", stdout)
	}
}

func TestACPHandleRemainingErrors(t *testing.T) {
	e := hosttest.New(t)
	s := newTestACPServer(t, e, &bytes.Buffer{})
	defer s.close()
	ctx := context.Background()
	call := func(method, params string) (any, *acpRPCError) {
		return s.handle(ctx, acpRequest{Method: method, Params: json.RawMessage(params)})
	}
	for _, m := range []string{"session/load", "session/resume", "session/list", "session/set_config_option", "logout"} {
		if _, err := call(m, `{}`); err == nil || err.Code != -32601 {
			t.Errorf("%s = %v", m, err)
		}
	}
	if _, err := call("session/prompt", `{"sessionId":"ghost","prompt":[{"type":"text","text":"hi"}]}`); err == nil || err.Message != "unknown session" {
		t.Errorf("unknown session = %v", err)
	}
	res, rpcErr := call("session/new", `{}`)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	sid := res.(map[string]any)["sessionId"].(string)
	if _, err := call("session/prompt", `{"sessionId":"`+sid+`","prompt":[{"type":"image","data":"x"},{"type":"text","text":"  "}]}`); err == nil || !strings.Contains(err.Message, "no text") {
		t.Errorf("no text = %v", err)
	}
	// Other notifications and cancels of unknown sessions are ignored.
	s.handleNotification(acpRequest{Method: "session/other"})
	s.handleNotification(acpRequest{Method: "session/cancel", Params: json.RawMessage(`{"sessionId":"ghost"}`)})

	// Closing a session cancels the turn it is running.
	cancelled := false
	s.sessions[sid].stateMu.Lock()
	s.sessions[sid].cancel = func() { cancelled = true }
	s.sessions[sid].stateMu.Unlock()
	s.closeSession(sid)
	if !cancelled {
		t.Error("closing a session did not cancel its turn")
	}
}
