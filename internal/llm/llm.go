// Package llm provides provider-agnostic LLM runtime primitives:
// per-model adaptive token estimation, 429 hedge-throttle guards, and
// spend budget metering — all instance-scoped with zero global state.
package llm

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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

// ---------------------------------------------------------------------------
// Hedge Throttle Guard
// ---------------------------------------------------------------------------

// ThrottleGuard suppresses speculative request hedging for a quiet window
// after a provider returns 429 Too Many Requests.
type ThrottleGuard struct {
	until atomic.Int64 // unix nanos
}

// Mark suppresses hedging for quiet duration starting from now.
func (g *ThrottleGuard) Mark(now time.Time, quiet time.Duration) {
	g.until.Store(now.Add(quiet).UnixNano())
}

// IsThrottled reports whether hedging is currently suppressed at now.
func (g *ThrottleGuard) IsThrottled(now time.Time) bool {
	return now.UnixNano() < g.until.Load()
}

// Delay returns base when not throttled, or 0 while throttled.
func (g *ThrottleGuard) Delay(base time.Duration, now time.Time) time.Duration {
	if g.IsThrottled(now) {
		return 0
	}
	return base
}

// ---------------------------------------------------------------------------
// Budget Meter
// ---------------------------------------------------------------------------

// BudgetMeter tracks spend for an agent/process against a daily cap.
// A nil BudgetMeter tracks nothing and never refuses.
type BudgetMeter struct {
	mu         sync.Mutex
	cap, prior float64
	spent      float64
}

// NewBudgetMeter creates a BudgetMeter with cap and prior spend already used.
func NewBudgetMeter(capUSD, priorUSD float64) *BudgetMeter {
	return &BudgetMeter{cap: capUSD, prior: priorUSD}
}

// Spent returns spend accumulated in this meter instance.
func (m *BudgetMeter) Spent() float64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.spent
}

// Add records costUSD of spend.
func (m *BudgetMeter) Add(costUSD float64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.spent += costUSD
	m.mu.Unlock()
}

// Check returns ErrBudget if prior+spent has reached or exceeded cap.
func (m *BudgetMeter) Check() error {
	if m == nil || m.cap <= 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.prior+m.spent >= m.cap {
		return ErrBudget
	}
	return nil
}
