package voice

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/agents/voice/brain"
)

// modelServer stands in for OpenRouter.
func modelServer(t testing.TB, answer http.HandlerFunc) {
	srv := httptest.NewServer(answer)
	t.Cleanup(srv.Close)
	t.Setenv("AXON_OPENROUTER_URL", srv.URL)
}

func TestOpenRouterSSEToolCallParsing(t *testing.T) {
	sseBody := strings.Join([]string{
		`data: {"provider":"Cloudflare","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_99","type":"function","function":{"name":"pc_","arguments":""}}]}}]}`,
		`data: {"provider":"Cloudflare","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"audio","arguments":"{\"action\":"}}]}}]}`,
		`data: {"provider":"Cloudflare","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"status\"}"}}]}}],"usage":{"prompt_tokens":120,"completion_tokens":14,"cost":0.00001}}`,
		`data: [DONE]`,
		"",
	}, "\n")

	origHTTP := voiceHTTP
	defer func() { voiceHTTP = origHTTP }()
	voiceHTTP = &http.Client{Transport: testRTFunc(func(_ *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		rec.Header().Set("Content-Type", "text/event-stream")
		_, _ = rec.WriteString(sseBody)
		return rec.Result(), nil
	})}

	msg, st, err := streamToolCallOnce(context.Background(), "test-key", nil, nil, map[string]any{}, nil)
	if err != nil {
		t.Fatalf("streamToolCallOnce: %v", err)
	}
	if st.provider != "Cloudflare" || len(msg.ToolCalls) != 1 {
		t.Fatalf("unexpected msg/stat: msg=%+v st=%+v", msg, st)
	}
	tc := msg.ToolCalls[0]
	if tc.ID != "call_99" || tc.Function.Name != "pc_audio" || tc.Function.Arguments != `{"action":"status"}` {
		t.Fatalf("reassembled ToolCall mismatch: %+v", tc)
	}
}

type testRTFunc func(*http.Request) (*http.Response, error)

func (f testRTFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The same holds for the brain: no answer at all is an error, not a short one.
func TestABrainErrorIsNotAnEmptyAnswer(t *testing.T) {
	for name, body := range map[string]string{
		"plain":  `{"error":{"code":502,"message":"provider is down"}}`,
		"stream": "data: {\"error\":{\"code\":502,\"message\":\"provider is down\"}}\n\n",
		"empty":  "data: [DONE]\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			modelServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
			ctx, cancel := context.WithTimeout(context.Background(), 1100*time.Millisecond) // no room for retries
			defer cancel()
			msg, _, err := streamToolCallOnce(ctx, "k", []brain.ChatMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
			if err == nil {
				t.Errorf("brain answered %+v", msg)
			}
			if text, err := chat(ctx, "k", "hi", false); err == nil {
				t.Errorf("chat answered %q", text)
			}
		})
	}
}
