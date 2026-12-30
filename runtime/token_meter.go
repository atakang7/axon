package axon

import (
	"encoding/json"
	"sync"

	"github.com/atakang7/axon/v2/internal/llm"
)

const defaultBytesPerToken = llm.DefaultBytesPerToken

type tokenMeter struct {
	once  sync.Once // the zero value works, also from several goroutines
	inner *llm.TokenEstimator
}

var meter = &tokenMeter{inner: llm.NewTokenEstimator()}

func (t *tokenMeter) estimator() *llm.TokenEstimator {
	t.once.Do(func() {
		if t.inner == nil {
			t.inner = llm.NewTokenEstimator()
		}
	})
	return t.inner
}

func (t *tokenMeter) observe(model string, payloadBytes, promptTokens int) {
	t.estimator().Observe(model, payloadBytes, promptTokens)
}

func (t *tokenMeter) bytesPerToken(model string) float64 {
	return t.estimator().BytesPerToken(model)
}

func (t *tokenMeter) tokens(model string, payloadBytes int) int {
	return t.estimator().Tokens(model, payloadBytes)
}

// requestPayloadBytes is the part of a request that the provider tokenizes.
func requestPayloadBytes(req Request) (int, error) {
	data, err := json.Marshal(struct {
		Messages []Msg           `json:"messages"`
		Tools    []ToolSpec      `json:"tools,omitempty"`
		Format   json.RawMessage `json:"response_format,omitempty"`
	}{wireMessages(req.Messages), req.Tools, req.ResponseFormat})
	return len(data), err
}

// modelName reports the routed model id when the Model exposes one.
func modelName(m Model) string {
	if named, ok := m.(interface{ Model() string }); ok {
		return named.Model()
	}
	return ""
}
