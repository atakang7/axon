package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAnthropicRequestsCarryCacheBreakpoints(t *testing.T) {
	msgs := []Msg{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "do it"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Type: "function"}}},
		{Role: "tool", ToolCallID: "c1", Content: "result"},
	}
	raw, _ := json.Marshal(cacheMarked(msgs, "anthropic/claude-sonnet-5.5"))
	if n := strings.Count(string(raw), `"cache_control"`); n != 3 {
		t.Fatalf("want breakpoints on system and the last two texts, got %d: %s", n, raw)
	}
	if !strings.Contains(string(raw), `"tool_calls"`) || !strings.Contains(string(raw), `"tool_call_id":"c1"`) {
		t.Fatalf("other fields must survive: %s", raw)
	}
	plain, _ := json.Marshal(cacheMarked(msgs, "xiaomi/mimo-v2.6-pro"))
	if strings.Contains(string(plain), "cache_control") {
		t.Fatalf("other models get no marks: %s", plain)
	}
}

// An error inside a 200 stream is a provider failure with a status.
func TestStreamErrorKeepsItsStatus(t *testing.T) {
	body := sseLines(`data: {"error":{"code":502,"message":"JSON error injected into SSE stream","metadata":{"error_type":"provider_unavailable"}}}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := readStream(ctx, body, Stream{}, cancel, DefaultIdleTimeout)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 502 {
		t.Fatalf("err = %v, want an APIError 502", err)
	}
}
