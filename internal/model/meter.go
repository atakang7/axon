package model

import (
	"encoding/json"

	"github.com/atakang7/axon/v2/internal/llm"
)

// Meter knows how many bytes make a token for each model. Every reply teaches
// it.
var Meter = llm.NewTokenEstimator()

// PayloadBytes is the part of a request that the provider tokenizes.
func PayloadBytes(req Request) (int, error) {
	data, err := json.Marshal(struct {
		Messages []Msg           `json:"messages"`
		Tools    []ToolSpec      `json:"tools,omitempty"`
		Format   json.RawMessage `json:"response_format,omitempty"`
	}{wireMessages(req.Messages), req.Tools, req.ResponseFormat})
	return len(data), err
}

// NameOf reports the routed model id when the Model exposes one.
func NameOf(m Model) string {
	if named, ok := m.(interface{ Model() string }); ok {
		return named.Model()
	}
	return ""
}
