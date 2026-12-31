package axon

import (
	"context"
	"encoding/json"
	"strings"
)

// wireMessages is the conversation as the provider receives it. Reasoning
// from the current turn (after the last user message) goes back with its
// reply, so the model continues its plan across tool calls instead of
// re-deriving it on every call: without it a 2026-12-19 run thought ~3x as
// much per call and dropped half-made plans. Reasoning from earlier turns is
// dropped; providers ignore it and it would be paid again.
func wireMessages(msgs []Msg) []Msg {
	last := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			last = i
			break
		}
	}
	for i := 0; i < last; i++ {
		if msgs[i].Reasoning == "" {
			continue
		}
		out := append([]Msg(nil), msgs...)
		for j := i; j < last; j++ {
			out[j].Reasoning = ""
		}
		return out
	}
	return msgs
}

// cacheMarked adds prompt-cache breakpoints for models that cache only where
// the request marks it; every other model caches a repeated prefix by itself
// and gets msgs unchanged. Without the marks every request paid the whole
// context at the full price: the eval of 2026-10-28 measured a 0% cache hit
// for Claude against 74-84% for MiMo. The breakpoints are the system message,
// which with the tools before it is the stable prefix, and the last two
// messages with text, so each request reads the previous one's prefix from the
// cache. Anthropic allows four.
func cacheMarked(msgs []Msg, model string) any {
	if !needsCacheMarks(model) || len(msgs) == 0 {
		return msgs
	}
	raw, err := json.Marshal(msgs)
	if err != nil {
		return msgs
	}
	var out []map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return msgs
	}
	mark := func(i int) bool {
		text, ok := out[i]["content"].(string)
		if !ok || text == "" {
			return false
		}
		out[i]["content"] = []map[string]any{{"type": "text", "text": text, "cache_control": map[string]string{"type": "ephemeral"}}}
		return true
	}
	if msgs[0].Role == "system" {
		mark(0)
	}
	for i, marked := len(out)-1, 0; i > 0 && marked < 2; i-- {
		if mark(i) {
			marked++
		}
	}
	return out
}

func needsCacheMarks(model string) bool {
	m := strings.ToLower(model)
	return strings.HasPrefix(m, "anthropic/") || strings.HasPrefix(m, "claude") ||
		strings.HasPrefix(m, "google/") || strings.HasPrefix(m, "gemini")
}

// withWireReasoning attaches the standard reasoning_content wire field when
// replaying current-turn reasoning across tool calls. A model plug that uses
// a different wire shape can transform body["messages"] in TransformBody.
func withWireReasoning(messages any) any {
	switch m := messages.(type) {
	case []Msg:
		has := false
		for i := range m {
			if m[i].Role == "assistant" && m[i].Reasoning != "" {
				has = true
				break
			}
		}
		if !has {
			return messages
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return messages
		}
		var out []map[string]any
		if json.Unmarshal(raw, &out) != nil {
			return messages
		}
		applyWireReasoning(out)
		return out
	case []map[string]any:
		applyWireReasoning(m)
		return m
	default:
		return messages
	}
}

func applyWireReasoning(msgs []map[string]any) {
	for _, m := range msgs {
		if m["role"] != "assistant" {
			continue
		}
		text, ok := m["reasoning"].(string)
		if !ok || text == "" {
			continue
		}
		m["reasoning_content"] = text
	}
}

func (c *Client) requestBody(ctx context.Context, req Request) ([]byte, error) {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = c.cfg.MaxTokens
	}

	body := map[string]any{
		"model":          c.cfg.Provider.Model,
		"messages":       withWireReasoning(withImageParts(cacheMarked(wireMessages(req.Messages), c.cfg.Provider.Model), c.AcceptsImages())),
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"max_tokens":     maxTokens,
	}

	if len(req.Tools) > 0 {
		body["tools"] = wireTools(req.Tools)
		body["parallel_tool_calls"] = true
	}

	if len(req.ResponseFormat) > 0 {
		body["response_format"] = req.ResponseFormat
	}

	c.addReasoning(body, req)

	if len(c.cfg.Provider.Extra) > 0 {
		body["provider"] = c.cfg.Provider.Extra
	}

	if c.cfg.Temperature != nil {
		body["temperature"] = *c.cfg.Temperature
	}

	if c.cfg.TransformBody != nil {
		c.cfg.TransformBody(ctx, req, body)
	}

	return json.Marshal(body)
}

func wireTools(defs []ToolSpec) []map[string]any {
	tools := make([]map[string]any, len(defs))
	for i, t := range defs {
		tools[i] = map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  t.Schema,
			},
		}
	}
	return tools
}

func (c *Client) addReasoning(body map[string]any, req Request) {
	effort := c.cfg.ReasoningEffort
	if req.ReasoningEffort != "" {
		effort = req.ReasoningEffort
	}
	if effort != "" || c.cfg.ExcludeReasoning {
		reasoning := map[string]any{}
		if effort != "" {
			reasoning["effort"] = effort
		}
		if c.cfg.ExcludeReasoning {
			reasoning["exclude"] = true
			body["include_reasoning"] = false
		}
		body["reasoning"] = reasoning
	}
}
