package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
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
		Builtins:     []string{"read"},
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

func TestReplyConsumeSplitToolCallMetadata(t *testing.T) {
	r := &reply{
		toolArgs: map[int]*strings.Builder{},
		toolMeta: map[int]ToolCall{},
	}
	var streamedNames []string
	var streamedDeltas []string
	stream := Stream{
		ToolArgs: func(name, delta string) {
			streamedNames = append(streamedNames, name)
			streamedDeltas = append(streamedDeltas, delta)
		},
	}

	// Tool index 1 arrives before index 0; index 0 splits id/type and function.name across chunks.
	lines := []string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"no_args"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function"}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`,
		// Repeated name on a later chunk must not duplicate the tool name.
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read_file","arguments":"\"a.go\"}"}}]}}]}`,
		`data: [DONE]`,
	}
	for _, l := range lines {
		r.consume(l, stream)
	}

	msg := r.message()
	if len(msg.ToolCalls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d", len(msg.ToolCalls))
	}
	if msg.ToolCalls[0].ID != "call_a" || msg.ToolCalls[0].Type != "function" || msg.ToolCalls[0].Function.Name != "read_file" {
		t.Fatalf("unexpected tool call 0: %+v", msg.ToolCalls[0])
	}
	if msg.ToolCalls[0].Function.Arguments != `{"path":"a.go"}` {
		t.Fatalf("unexpected tool call 0 args: %q", msg.ToolCalls[0].Function.Arguments)
	}
	if msg.ToolCalls[1].ID != "call_b" || msg.ToolCalls[1].Function.Name != "no_args" || msg.ToolCalls[1].Function.Arguments != "{}" {
		t.Fatalf("unexpected tool call 1: %+v", msg.ToolCalls[1])
	}
	if len(streamedNames) != 2 || streamedNames[0] != "read_file" || streamedNames[1] != "read_file" {
		t.Fatalf("unexpected streamed tool names: %v", streamedNames)
	}
	if strings.Join(streamedDeltas, "") != `{"path":"a.go"}` {
		t.Fatalf("unexpected streamed deltas: %v", streamedDeltas)
	}
}

func TestReadSliceUTF8TruncationAndZeroLimits(t *testing.T) {
	dir := t.TempDir()
	// Build a single line > 8192 bytes whose boundary lands inside a 3-byte UTF-8 rune ("€" = 3 bytes).
	longLine := strings.Repeat("a", 8191) + "€€€tail"
	p := filepath.Join(dir, "utf8.txt")
	if err := os.WriteFile(p, []byte(longLine+"\nsecond\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sess := LoadOrCreateSessionAt(filepath.Join(dir, "s.json"))
	if err := sess.SetCwd(dir); err != nil {
		t.Fatal(err)
	}
	tool := ReadTool(sess, Limits{}) // zero limits must fall back to defaults

	out, err := tool.Fn(context.Background(), json.RawMessage(`{"path":"utf8.txt","mode":"slice","offset":1,"limit":2}`))
	if err != nil {
		t.Fatalf("slice read failed: %v", err)
	}
	if !utf8.ValidString(out) {
		t.Fatalf("truncated line produced invalid UTF-8")
	}
	if !strings.Contains(out, "...[line truncated]") || !strings.Contains(out, "2\tsecond") {
		t.Fatalf("unexpected slice output: %q", out)
	}

	fullOut, err := tool.Fn(context.Background(), json.RawMessage(`{"path":"utf8.txt","mode":"full"}`))
	if err != nil {
		t.Fatalf("full read failed: %v", err)
	}
	if strings.Contains(fullOut, "full read refused") || !strings.Contains(fullOut, "second") {
		t.Fatalf("zero-limit full read should use default cap, got: %q", fullOut)
	}
}

func TestExecZeroLimitsFallback(t *testing.T) {
	dir := t.TempDir()
	sess := LoadOrCreateSessionAt(filepath.Join(dir, "s.json"))
	if err := sess.SetCwd(dir); err != nil {
		t.Fatal(err)
	}

	p, _, err := parseAndValidateExecInput(json.RawMessage(`{"command":"echo hi"}`), sess, Limits{})
	if err != nil {
		t.Fatalf("parseAndValidateExecInput failed: %v", err)
	}
	if p.TailLines <= 0 {
		t.Fatalf("expected positive TailLines fallback, got %d", p.TailLines)
	}
	if p.TimeoutSeconds <= 0 {
		t.Fatalf("expected positive TimeoutSeconds fallback, got %d", p.TimeoutSeconds)
	}
}

func TestBackoffForAndRetryAfterHint(t *testing.T) {
	if got := backoffFor(1, time.Minute); got != 5*time.Second {
		t.Fatalf("attempt 1 = %v, want 5s", got)
	}
	if got := backoffFor(2, time.Minute); got != 10*time.Second {
		t.Fatalf("attempt 2 = %v, want 10s", got)
	}
	if got := backoffFor(3, 15*time.Second); got != 15*time.Second {
		t.Fatalf("attempt 3 capped = %v, want 15s", got)
	}
	if got := backoffFor(1, 2*time.Second); got != 2*time.Second {
		t.Fatalf("cap below 5s = %v, want 2s", got)
	}
	if got := backoffFor(0, 0); got != 5*time.Second {
		t.Fatalf("attempt 0 default cap = %v, want 5s", got)
	}

	if got := retryAfterHint(nil); got != 0 {
		t.Fatalf("nil err hint = %v, want 0", got)
	}
	if got := retryAfterHint(errors.New("plain")); got != 0 {
		t.Fatalf("plain err hint = %v, want 0", got)
	}
	wrapped := fmt.Errorf("wrap: %w", &APIError{Status: 429, RetryAfter: 12 * time.Second})
	if got := retryAfterHint(wrapped); got != 12*time.Second {
		t.Fatalf("wrapped APIError hint = %v, want 12s", got)
	}
}

func TestLooksLikeDanglingIntentAndUnusableReply(t *testing.T) {
	if !looksLikeDanglingIntent("Fixing both:") {
		t.Fatal("expected short trailing colon to be dangling intent")
	}
	if looksLikeDanglingIntent("Done.") {
		t.Fatal("period ending is not dangling intent")
	}
	if looksLikeDanglingIntent("```go\nfoo:\n```:") {
		t.Fatal("code fence should not be dangling intent")
	}

	if unusableReply(nil) == "" {
		t.Fatal("nil msg should be unusable")
	}
	if unusableReply(&Msg{Content: "   "}) == "" {
		t.Fatal("blank msg should be unusable")
	}
	if unusableReply(&Msg{Content: "<tool_call></tool_call>"}) == "" {
		t.Fatal("pure tool markup should be unusable")
	}
	if unusableReply(&Msg{Content: "The tool_call tag is handled by the parser."}) != "" {
		t.Fatal("prose mentioning tool_call should be usable")
	}
	if unusableReply(&Msg{ToolCalls: []ToolCall{{ID: "1"}}}) != "" {
		t.Fatal("msg with tool calls should be usable")
	}
	if got := joinNotes("", "a", "", "b"); got != "a\n\nb" {
		t.Fatalf("joinNotes = %q, want %q", got, "a\n\nb")
	}
}

type blockingLimitModel struct {
	calls        atomic.Int32
	reportCalled chan struct{}
}

func (m *blockingLimitModel) Complete(ctx context.Context, req Request) (*Msg, error) {
	n := m.calls.Add(1)
	if n == 1 {
		tc := ToolCall{ID: "tc1", Type: "function"}
		tc.Function.Name = "noop"
		tc.Function.Arguments = `{}`
		return &Msg{Role: "assistant", ToolCalls: []ToolCall{tc}}, nil
	}
	// Second call is reportAtLimit: signal and block until cancelled by Interrupt().
	close(m.reportCalled)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestReportAtLimitInterruptible(t *testing.T) {
	dir := t.TempDir()
	m := &blockingLimitModel{reportCalled: make(chan struct{})}
	sess := LoadOrCreateSessionAt(filepath.Join(dir, "session.json"))
	if err := sess.SetCwd(dir); err != nil {
		t.Fatal(err)
	}

	ag, err := New(Config{
		Model:         m,
		SystemPrompt:  "test",
		Session:       sess,
		MaxIterations: 1,
		Tools: []Tool{{
			Name:        "noop",
			Description: "noop",
			Schema:      map[string]any{"type": "object"},
			Fn:          func(ctx context.Context, args json.RawMessage) (string, error) { return "ok", nil },
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ag.Close()

	go func() {
		<-m.reportCalled
		// Interrupt must cancel the in-flight reportAtLimit model call.
		if !ag.Interrupt() {
			t.Errorf("expected Interrupt() to return true during reportAtLimit")
		}
	}()

	_, err = ag.Step(context.Background(), "trigger limit")
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("expected ErrInterrupted, got %v", err)
	}
}

func TestAgentFullLifecycleWriteReadUndoSessionPersist(t *testing.T) {
	dir := t.TempDir()
	sessPath := filepath.Join(dir, "session.json")
	sess := LoadOrCreateSessionAt(sessPath)
	if err := sess.SetCwd(dir); err != nil {
		t.Fatal(err)
	}

	targetFile := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(targetFile, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var step atomic.Int32
	model := fakeModelFunc(func(ctx context.Context, req Request) (*Msg, error) {
		switch step.Add(1) {
		case 1:
			// Read-before-edit rule: read existing file first.
			tc := ToolCall{ID: "c1", Type: "function"}
			tc.Function.Name = "read_file"
			tc.Function.Arguments = `{"path":"hello.txt","mode":"slice"}`
			return &Msg{Role: "assistant", ToolCalls: []ToolCall{tc}}, nil
		case 2:
			tc := ToolCall{ID: "c2", Type: "function"}
			tc.Function.Name = "edit"
			tc.Function.Arguments = `{"path":"hello.txt","old_string":"original","new_string":"updated"}`
			return &Msg{Role: "assistant", ToolCalls: []ToolCall{tc}}, nil
		default:
			if req.Stream.Token != nil {
				req.Stream.Token("All done.")
			}
			return &Msg{Role: "assistant", Content: "All done."}, nil
		}
	})

	ag, err := New(Config{
		Model:        model,
		SystemPrompt: "test lifecycle",
		Builtins:     []string{"read", "edit"},
		Session:      sess,
		Settings:     Settings{Goals: GoalSettings{DisableNudges: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ag.Close()

	res, err := ag.Step(context.Background(), "update hello.txt")
	if err != nil {
		t.Fatalf("Step failed: %v", err)
	}
	if res.Assistant != "All done." || len(res.ToolCalls) != 2 || res.Turn != 1 {
		t.Fatalf("unexpected StepResult: %+v", res)
	}

	gotBytes, err := os.ReadFile(targetFile)
	if err != nil || string(gotBytes) != "updated\n" {
		t.Fatalf("file after write = %q, err=%v", string(gotBytes), err)
	}

	// Reload from disk and verify persistence.
	reloaded := LoadOrCreateSessionAt(sessPath)
	if reloaded.Turn != 1 || len(reloaded.Edits) != 1 || len(reloaded.Messages) < 5 {
		t.Fatalf("reloaded session incomplete: turn=%d edits=%d msgs=%d", reloaded.Turn, len(reloaded.Edits), len(reloaded.Messages))
	}

	// Undo must restore byte-for-byte original contents.
	revertedPath, ok := ag.Undo()
	if !ok || filepath.Base(revertedPath) != "hello.txt" {
		t.Fatalf("Undo() = (%q, %v), want hello.txt, true", revertedPath, ok)
	}
	restored, err := os.ReadFile(targetFile)
	if err != nil || string(restored) != "original\n" {
		t.Fatalf("file after undo = %q, err=%v", string(restored), err)
	}
}

type fakeModelFunc func(ctx context.Context, req Request) (*Msg, error)

func (f fakeModelFunc) Complete(ctx context.Context, req Request) (*Msg, error) {
	return f(ctx, req)
}
