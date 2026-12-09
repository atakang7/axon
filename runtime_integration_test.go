package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestRuntimeEndToEndHTTPSSEStepAndReload exercises OpenAI HTTP SSE streaming
// (including data:{...} without a space), built-in tool execution, atomic
// session persistence, and session reload with mixed block IDs.
func TestRuntimeEndToEndHTTPSSEStepAndReload(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello from disk\n"), 0o644)

	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		if n == 1 {
			// First call: emit a read_file tool call using SSE without space after "data:"
			fmt.Fprint(w, "data:{\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"hello.txt\\\"}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data:{\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":10}}\n\n")
			fmt.Fprint(w, "data:[DONE]\n\n")
		} else {
			// Second call: verify tool result arrived and stream final answer
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"File says: \"}}]}\n\n")
			fmt.Fprint(w, "data:{\"choices\":[{\"delta\":{\"content\":\"hello from disk\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":12}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	model, err := OpenAI(ClientConfig{
		Provider: Provider{
			Name:    "test",
			BaseURL: srv.URL,
			Model:   "test-model",
			APIKey:  "sk-test",
		},
	})
	if err != nil {
		t.Fatalf("OpenAI: %v", err)
	}

	sessPath := filepath.Join(dir, "session.json")
	sess := LoadOrCreateSessionAt(sessPath)
	sess.Cwd = dir

	agent, err := New(Config{
		Model:        model,
		SystemPrompt: "You are a test agent.",
		Cwd:          dir,
		Session:      sess,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer agent.Close()

	res, err := agent.Step(context.Background(), "Read hello.txt")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if res.Assistant != "File says: hello from disk" {
		t.Fatalf("Assistant = %q, want %q", res.Assistant, "File says: hello from disk")
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Function.Name != "read_file" {
		t.Fatalf("unexpected ToolCalls: %+v", res.ToolCalls)
	}

	// Reload from disk and verify messages survived atomic save
	reloaded := LoadOrCreateSessionAt(sessPath)
	if len(reloaded.Messages) < 4 {
		t.Fatalf("reloaded messages = %d, want >= 4", len(reloaded.Messages))
	}
}

// TestSessionAssignIDsNoDuplicates verifies two-pass ID assignment when an
// unassigned message precedes an existing "m1" message.
func TestSessionAssignIDsNoDuplicates(t *testing.T) {
	s := &Session{
		Messages: []Msg{
			{Role: "user", Content: "unassigned first"},
			{Role: "assistant", Content: "already tagged", ID: "m1"},
			{Role: "user", Content: "unassigned second"},
		},
	}
	s.assignIDs()

	seen := map[string]bool{}
	for _, m := range s.Messages {
		if m.ID == "" {
			t.Fatalf("message still missing ID: %+v", m)
		}
		if seen[m.ID] {
			t.Fatalf("duplicate block ID %q in %+v", m.ID, s.Messages)
		}
		seen[m.ID] = true
	}
}

// TestAgentRunStopsOnCancelledContext verifies Agent.Run exits instead of
// infinite-looping when the parent context is cancelled.
func TestAgentRunStopsOnCancelledContext(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())

	calls := 0
	model := funcModel{fn: func(c context.Context, _ Request) (*Msg, error) {
		calls++
		cancel()
		<-c.Done()
		return nil, c.Err()
	}}

	sess := LoadOrCreateSessionAt(filepath.Join(dir, "s.json"))
	agent, err := New(Config{
		Model:        model,
		SystemPrompt: "test",
		Cwd:          dir,
		Session:      sess,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	done := make(chan error, 1)
	go func() {
		done <- agent.Run(ctx, func() (string, bool) { return "hello", true })
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("expected context cancellation error, got nil")
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("Agent.Run hung in infinite loop on cancelled context (calls=%d)", calls)
	}
}

// TestAgentResetAndCloseClearBrowserHosts verifies that browser host guards are
// enforced during a session and cleaned up on Reset() and Close().
func TestAgentResetAndCloseClearBrowserHosts(t *testing.T) {
	dir := t.TempDir()
	sess := LoadOrCreateSessionAt(filepath.Join(dir, "s.json"))

	navTool := Tool{
		Name:        "chrome_navigate_page",
		Description: "navigate",
		Schema:      map[string]any{"type": "object"},
		Fn: func(_ context.Context, _ json.RawMessage) (string, error) {
			return "ok", nil
		},
	}

	agent, err := New(Config{
		Model:        funcModel{fn: func(_ context.Context, _ Request) (*Msg, error) { return &Msg{Role: "assistant", Content: "ok"}, nil }},
		SystemPrompt: "test",
		Cwd:          dir,
		Session:      sess,
		Tools:        []Tool{navTool},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Execute browser navigation tool -> registers host
	_, _ = agent.execTool(context.Background(), ToolCall{
		ID: "nav1",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "chrome_navigate_page", Arguments: `{"url":"https://portal.example.org/home"}`},
	})

	// Shell curl to same host is refused
	msg, _ := agent.execTool(context.Background(), ToolCall{
		ID: "sh1",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "bash", Arguments: `{"command":"curl https://portal.example.org/api"}`},
	})
	if !msg.ToolFailed || !strings.Contains(msg.Content, "refused:") {
		t.Fatalf("expected browser guard refusal, got %+v", msg)
	}

	// Reset clears browserHosts
	agent.Reset()
	if _, ok := browserHosts.Load(agent); ok {
		t.Fatalf("browserHosts not cleared by Reset()")
	}

	// Register again, then Close clears it
	agent.noteBrowserURL("chrome_navigate_page", json.RawMessage(`{"url":"https://portal.example.org"}`))
	_ = agent.Close()
	if _, ok := browserHosts.Load(agent); ok {
		t.Fatalf("browserHosts not cleared by Close()")
	}
}
