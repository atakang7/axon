// Package llm provides provider-agnostic LLM runtime primitives:
// per-model adaptive token estimation, 429 hedge-throttle guards, and
// spend budget metering — all instance-scoped with zero global state.
package llm

import (
	"errors"
	"strings"
	"sync"
)

// ErrBudget is returned when a spend meter reaches its configured cap.
var ErrBudget = errors.New("llm: budget reached")

// ---------------------------------------------------------------------------
// Adaptive Token Estimator
// ---------------------------------------------------------------------------

const (
	DefaultBytesPerToken = 3.0
	minBytesPerToken     = 1.5
	maxBytesPerToken     = 5.0
	minCalibrationBytes  = 4096
	tokenSafety          = 1.08
)

// TokenEstimator learns the bytes-per-token ratio per model from observed
// provider-reported prompt_tokens. Safe for concurrent use.
type TokenEstimator struct {
	mu    sync.Mutex
	ratio map[string]float64
}

// NewTokenEstimator returns an initialized TokenEstimator.
func NewTokenEstimator() *TokenEstimator {
	return &TokenEstimator{ratio: map[string]float64{}}
}

func estimatorKey(model string) string { return strings.TrimSuffix(model, ":free") }

// Observe records one real request to calibrate the ratio for model.
func (t *TokenEstimator) Observe(model string, payloadBytes, promptTokens int) {
	if payloadBytes < minCalibrationBytes || promptTokens <= 0 {
		return
	}
	r := float64(payloadBytes) / float64(promptTokens)
	r = max(minBytesPerToken, min(maxBytesPerToken, r))
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ratio == nil {
		t.ratio = map[string]float64{}
	}
	keys := []string{""}
	if mk := estimatorKey(model); mk != "" {
		keys = append(keys, mk)
	}
	for _, k := range keys {
		if old, ok := t.ratio[k]; ok {
			t.ratio[k] = 0.7*old + 0.3*r
		} else {
			t.ratio[k] = r
		}
	}
}

// BytesPerToken returns the learned bytes-per-token ratio for model.
func (t *TokenEstimator) BytesPerToken(model string) float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r, ok := t.ratio[estimatorKey(model)]; ok {
		return r
	}
	if r, ok := t.ratio[""]; ok {
		return min(r, DefaultBytesPerToken)
	}
	return DefaultBytesPerToken
}

// Tokens estimates the prompt token count for payloadBytes on model.
func (t *TokenEstimator) Tokens(model string, payloadBytes int) int {
	if payloadBytes <= 0 {
		return 0
	}
	return int(float64(payloadBytes)/t.BytesPerToken(model)*tokenSafety) + 1
}
