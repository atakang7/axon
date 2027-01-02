package brain

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCompanionMemoryTiersMoodAndTime(t *testing.T) {
	dir := t.TempDir()
	m := LoadCompanionMemory(dir)
	base := time.Date(2026, 12, 20, 14, 0, 0, 0, time.Local)

	// Record 14 turns -> hot window stays capped at 10, 4 spill into PendingFold.
	for i := 1; i <= 14; i++ {
		m.Record(base.Add(time.Duration(i)*time.Minute), "User", fmt.Sprintf("turn %d", i))
	}
	if len(m.Turns) != hotWindowCap {
		t.Fatalf("hot turns = %d, want %d", len(m.Turns), hotWindowCap)
	}
	if len(m.PendingFold) != 4 {
		t.Fatalf("PendingFold = %d, want 4", len(m.PendingFold))
	}
	if prompt, ok := m.FoldPrompt(); !ok || !strings.Contains(prompt, "turn 1") {
		t.Fatalf("FoldPrompt = (%v, %q)", ok, prompt)
	}

	// ApplyFold commits digest, deduplicates and caps facts at 25, clears PendingFold.
	many := make([]string, 30)
	for i := range many {
		many[i] = fmt.Sprintf("fact %d", i)
	}
	m.ApplyFold("Built a test site and joked around.", append(many, "fact 0"))
	if len(m.Facts) != coreFactsCap {
		t.Fatalf("Facts len = %d, want %d", len(m.Facts), coreFactsCap)
	}
	if len(m.PendingFold) != 0 {
		t.Fatalf("PendingFold not cleared: %d", len(m.PendingFold))
	}

	// Organic mood holds within 2h and decays to late-night baseline after >2h.
	m.UpdateMood(base.Add(14*time.Minute), "flirty", "high", 3)
	if mood, energy, depth := m.EffectiveMood(base.Add(30 * time.Minute)); mood != "flirty" || energy != "high" || depth != 3 {
		t.Fatalf("active mood = (%s, %s, %d), want (flirty, high, 3)", mood, energy, depth)
	}
	late := time.Date(2026, 12, 21, 1, 30, 0, 0, time.Local)
	if mood, energy, depth := m.EffectiveMood(late); mood != "chill" || energy != "low" || depth != 1 {
		t.Fatalf("decayed late-night mood = (%s, %s, %d), want (chill, low, 1)", mood, energy, depth)
	}

	// CoolMood steps intensity back down on crisp practical turns.
	m.UpdateMood(base.Add(20*time.Minute), "tender", "low", 3)
	m.CoolMood(base.Add(21 * time.Minute))
	if _, _, depth := m.EffectiveMood(base.Add(21 * time.Minute)); depth != 2 {
		t.Fatalf("after 1 CoolMood depth = %d, want 2", depth)
	}
	m.CoolMood(base.Add(22 * time.Minute))
	if mood, energy, depth := m.EffectiveMood(base.Add(22 * time.Minute)); mood != "sharp" || energy != "high" || depth != 1 {
		t.Fatalf("after 2 CoolMood = (%s, %s, %d), want afternoon baseline (sharp, high, 1)", mood, energy, depth)
	}

	// Reload from disk preserves all tiers.
	reloaded := LoadCompanionMemory(dir)
	ctx := reloaded.FormatContext(base.Add(16 * time.Minute))
	for _, want := range []string{"afternoon", "Last spoke: 2m ago", "Core memory", "Built a test site", "turn 14"} {
		if !strings.Contains(ctx, want) {
			t.Fatalf("FormatContext missing %q:\n%s", want, ctx)
		}
	}
}
