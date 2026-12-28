package model

import (
	"math"
	"sync"
	"testing"

	"github.com/atakang7/axon/v2/internal/llm"
)

func TestTokenMeterObserveAndEstimate(t *testing.T) {
	m := llm.NewTokenEstimator()

	// Before any observation -> llm.DefaultBytesPerToken
	if got := m.BytesPerToken("deepseek/v3"); got != llm.DefaultBytesPerToken {
		t.Fatalf("initial bytesPerToken = %v, want %v", got, llm.DefaultBytesPerToken)
	}

	// Below minCalibrationBytes (4096) or non-positive tokens -> ignored
	m.Observe("deepseek/v3", 4095, 1000)
	m.Observe("deepseek/v3", 4096, 0)
	if got := m.BytesPerToken("deepseek/v3"); got != llm.DefaultBytesPerToken {
		t.Fatalf("ignored observations altered ratio: %v", got)
	}

	// Valid observation sets ratio and shares across :free suffix
	m.Observe("deepseek/v3:free", 8000, 2000) // ratio = 4.0
	if got := m.BytesPerToken("deepseek/v3"); got != 4.0 {
		t.Fatalf("bytesPerToken(base) = %v, want 4.0", got)
	}
	if got := m.BytesPerToken("deepseek/v3:free"); got != 4.0 {
		t.Fatalf("bytesPerToken(:free) = %v, want 4.0", got)
	}

	// Clamping to [1.5, 5.0]
	m2 := llm.NewTokenEstimator()
	m2.Observe("tiny", 5000, 5000) // 1.0 -> clamped to 1.5
	if got := m2.BytesPerToken("tiny"); got != 1.5 {
		t.Fatalf("min clamp = %v, want 1.5", got)
	}
	m2.Observe("huge", 50000, 1000) // 50.0 -> clamped to 5.0
	if got := m2.BytesPerToken("huge"); got != 5.0 {
		t.Fatalf("max clamp = %v, want 5.0", got)
	}

	// Empty model must update "" key only ONCE (0.7*old + 0.3*new), not twice
	m3 := llm.NewTokenEstimator()
	m3.Observe("", 8000, 4000) // 2.0
	m3.Observe("", 8000, 2000) // 4.0 -> EMA = 0.7*2.0 + 0.3*4.0 = 2.6
	wantEMA := 0.7*2.0 + 0.3*4.0
	if got := m3.BytesPerToken(""); math.Abs(got-wantEMA) > 1e-9 {
		t.Fatalf("empty-model EMA = %v, want %v (double-updated?)", got, wantEMA)
	}

	// tokens() edge cases
	if got := m.Tokens("deepseek/v3", 0); got != 0 {
		t.Fatalf("tokens(0) = %d, want 0", got)
	}
	if got := m.Tokens("deepseek/v3", -5); got != 0 {
		t.Fatalf("tokens(-5) = %d, want 0", got)
	}
	if got := m.Tokens("deepseek/v3", 4000); got <= 1000 {
		t.Fatalf("tokens(4000 @ 4 b/t) = %d, want > 1000 due to safety factor", got)
	}
}

func TestTokenMeterConcurrent(t *testing.T) {
	m := llm.NewTokenEstimator()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 100 {
				m.Observe("m", 8192+j, 2048+id)
				_ = m.Tokens("m", 4096)
			}
		}(i)
	}
	wg.Wait()
}

func TestTokenMeterCalibratesPerModelFromProviderUsage(t *testing.T) {
	m := llm.NewTokenEstimator()
	if got := m.Tokens("m", 30000); got < 10000 {
		t.Fatalf("uncalibrated estimate must be conservative, got %d", got)
	}
	// Provider reports 4 bytes/token for m: estimates for m drop accordingly.
	for range 20 {
		m.Observe("m:free", 40000, 10000)
	}
	if got := m.Tokens("m", 40000); got < 10000 || got > 11500 {
		t.Fatalf("calibrated estimate %d, want ~10000 plus safety margin", got)
	}
	// An unobserved model never gets a laxer ratio than the default.
	if got := m.Tokens("other", 30000); got < 10000 {
		t.Fatalf("unknown model estimate %d is not conservative", got)
	}
	// Tiny payloads are template-dominated noise and do not calibrate.
	m.Observe("tiny", 100, 90)
	if got := m.BytesPerToken("tiny"); got != llm.DefaultBytesPerToken {
		t.Fatalf("tiny request calibrated the meter: ratio=%v", got)
	}
}
