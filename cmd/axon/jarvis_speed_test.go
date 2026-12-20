package main

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestJarvisSpendLimits(t *testing.T) {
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
	b.cost(jarvisDailyUSD())
	if err := b.spend(false); !errors.Is(err, errBudget) {
		t.Fatal("a call over the daily dollar cap was allowed")
	}
}

func TestJarvisFastestOrder(t *testing.T) {
	b := &speedBoard{Prov: map[string]*provSpeed{
		"slow":  {TTFT: 0.9, TPS: 80},
		"fast":  {TTFT: 0.2, TPS: 600},
		"burst": {TTFT: 0.6, TPS: 900},
		"down":  {TTFT: 0.1, TPS: 700, Fail: 3},
		"none":  {},
	}}
	if o := b.order(); len(o) != 3 || o[0] != "fast" || o[1] != "burst" || o[2] != "slow" {
		t.Fatalf("order %v", o)
	}
}
