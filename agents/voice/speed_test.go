package voice

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestAxonVoiceSpendLimits(t *testing.T) {
	b := &speedBoard{Prov: map[string]*provSpeed{}, path: filepath.Join(t.TempDir(), "p.json")}
	for i := 0; i < maxPerMinute; i++ {
		if err := b.spend(false); err != nil {
			t.Fatalf("call %d refused: %v", i+1, err)
		}
	}
	if err := b.spend(false); !errors.Is(err, errBudget) {
		t.Fatalf("call %d this minute was allowed", maxPerMinute+1)
	}
	b.minute = nil
	b.cost(voiceDailyUSD())
	if err := b.spend(false); !errors.Is(err, errBudget) {
		t.Fatal("a call over the daily dollar cap was allowed")
	}
}

func TestAFullMinuteDelaysACallInsteadOfLosingIt(t *testing.T) {
	full := func() *speedBoard {
		b := &speedBoard{Prov: map[string]*provSpeed{}, path: filepath.Join(t.TempDir(), "p.json")}
		for range maxPerMinute {
			b.minute = append(b.minute, time.Now().Add(-time.Minute+100*time.Millisecond))
		}
		return b
	}
	start := time.Now()
	if err := full().admit(t.Context(), false); err != nil || time.Since(start) < 50*time.Millisecond {
		t.Fatalf("got %v after %v", err, time.Since(start))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := full().admit(ctx, false); !errors.Is(err, errBudget) {
		t.Fatalf("no time to wait, got %v", err)
	}
}

func TestAxonVoiceProviderOrder(t *testing.T) {
	t.Setenv("AXON_VOICE_PROVIDER", "")
	b := &speedBoard{Prompt: 1000, Prov: map[string]*provSpeed{
		"pricey":     {TTFT: 0.3, TPS: 300, In: 1e-6, Out: 2e-6}, // fast but 5x the price
		"cheap":      {TTFT: 0.4, TPS: 450, In: 0.2e-6, Out: 0.4e-6},
		"slowcheap":  {TTFT: 2.0, TPS: 60, In: 0.1e-6, Out: 0.2e-6},
		"down":       {TTFT: 0.1, TPS: 700, In: 0.2e-6, Out: 0.3e-6, Fail: 3},
		"cloudflare": {TTFT: 0.5, TPS: 100, In: 0.3e-6, Out: 0.3e-6},
	}}
	if o := b.order(); len(o) != 3 || o[0] != "cloudflare" || o[1] != "cheap" || o[2] != "slowcheap" {
		t.Fatalf("order %v", o)
	}
}
