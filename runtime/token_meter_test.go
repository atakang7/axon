package axon

import (
	"math"
	"sync"
	"testing"
)

func TestTokenMeterObserveAndEstimate(t *testing.T) {
	m := &tokenMeter{}

	// Before any observation -> defaultBytesPerToken
	if got := m.bytesPerToken("deepseek/v3"); got != defaultBytesPerToken {
		t.Fatalf("initial bytesPerToken = %v, want %v", got, defaultBytesPerToken)
	}

	// Below minCalibrationBytes (4096) or non-positive tokens -> ignored
	m.observe("deepseek/v3", 4095, 1000)
	m.observe("deepseek/v3", 4096, 0)
	if got := m.bytesPerToken("deepseek/v3"); got != defaultBytesPerToken {
		t.Fatalf("ignored observations altered ratio: %v", got)
	}

	// Valid observation sets ratio and shares across :free suffix
	m.observe("deepseek/v3:free", 8000, 2000) // ratio = 4.0
	if got := m.bytesPerToken("deepseek/v3"); got != 4.0 {
		t.Fatalf("bytesPerToken(base) = %v, want 4.0", got)
	}
	if got := m.bytesPerToken("deepseek/v3:free"); got != 4.0 {
		t.Fatalf("bytesPerToken(:free) = %v, want 4.0", got)
	}

	// Clamping to [1.5, 5.0]
	m2 := &tokenMeter{}
	m2.observe("tiny", 5000, 5000) // 1.0 -> clamped to 1.5
	if got := m2.bytesPerToken("tiny"); got != 1.5 {
		t.Fatalf("min clamp = %v, want 1.5", got)
	}
	m2.observe("huge", 50000, 1000) // 50.0 -> clamped to 5.0
	if got := m2.bytesPerToken("huge"); got != 5.0 {
		t.Fatalf("max clamp = %v, want 5.0", got)
	}

	// Empty model must update "" key only ONCE (0.7*old + 0.3*new), not twice
	m3 := &tokenMeter{}
	m3.observe("", 8000, 4000) // 2.0
	m3.observe("", 8000, 2000) // 4.0 -> EMA = 0.7*2.0 + 0.3*4.0 = 2.6
	wantEMA := 0.7*2.0 + 0.3*4.0
	if got := m3.bytesPerToken(""); math.Abs(got-wantEMA) > 1e-9 {
		t.Fatalf("empty-model EMA = %v, want %v (double-updated?)", got, wantEMA)
	}

	// tokens() edge cases
	if got := m.tokens("deepseek/v3", 0); got != 0 {
		t.Fatalf("tokens(0) = %d, want 0", got)
	}
	if got := m.tokens("deepseek/v3", -5); got != 0 {
		t.Fatalf("tokens(-5) = %d, want 0", got)
	}
	if got := m.tokens("deepseek/v3", 4000); got <= 1000 {
		t.Fatalf("tokens(4000 @ 4 b/t) = %d, want > 1000 due to safety factor", got)
	}
}

func TestTokenMeterConcurrent(t *testing.T) {
	m := &tokenMeter{}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 100 {
				m.observe("m", 8192+j, 2048+id)
				_ = m.tokens("m", 4096)
			}
		}(i)
	}
	wg.Wait()
}
