package voice

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

func memoryIn(dir string) *CompanionMemory {
	return LoadCompanionMemory(stream.Open(filepath.Join(dir, "stream")), dir)
}

func testMemory(t *testing.T) *CompanionMemory { return memoryIn(t.TempDir()) }

// An update does not make Axon forget the conversation.
func TestAnOlderMemoryIsBroughtAlong(t *testing.T) {
	dir := t.TempDir()
	old := `{"turns":[{"at":"2026-12-20T14:01:00Z","speaker":"User","text":"build the shop"},{"at":"2026-12-20T14:02:00Z","speaker":"Axon Voice","text":"It is green."}],
	"pending_fold":[{"at":"2026-12-20T14:00:00Z","speaker":"User","text":"my sister is Ada"}],
	"digest":"They talked about Izmir.","facts":["likes jazz"],"mood":"playful","energy":"high","intensity":3,"mood_at":"2026-12-20T14:02:00Z","session_start":"2026-12-20T13:52:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "memory.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 14, 5, 0, 0, time.UTC)
	for range 2 { // and the second start does not undo what came after the first
		s := memoryIn(dir).FormatContext(now)
		for _, want := range []string{"Ada", "build the shop", "It is green.", "Izmir", "jazz", "mood=playful", "depth=3", "Session: 13 min", "Last spoke: 3m ago"} {
			if !strings.Contains(s, want) {
				t.Errorf("forgot %q:\n%s", want, s)
			}
		}
	}
}

func TestCompanionMemoryTiersMoodAndTime(t *testing.T) {
	dir := t.TempDir()
	m := memoryIn(dir)
	base := time.Date(2026, 12, 20, 14, 0, 0, 0, time.Local)

	// Record 14 turns -> hot window stays capped at 10, 4 spill into PendingFold.
	for i := 1; i <= 14; i++ {
		m.Record(base.Add(time.Duration(i)*time.Minute), "User", fmt.Sprintf("turn %d", i))
	}
	pending, hot := m.turns()
	if len(hot) != hotWindowCap {
		t.Fatalf("hot turns = %d, want %d", len(hot), hotWindowCap)
	}
	if len(pending) != 4 {
		t.Fatalf("%d turns wait, want 4", len(pending))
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
	if n := len(m.facts()); n != coreFactsCap {
		t.Fatalf("%d facts, want %d", n, coreFactsCap)
	}
	if pending, _ = m.turns(); len(pending) != 0 {
		t.Fatalf("%d turns still wait", len(pending))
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

	// A practical turn steps the depth down, then the mood lets go.
	m.UpdateMood(base.Add(20*time.Minute), "tender", "low", 3)
	m.CoolMood(base.Add(21 * time.Minute))
	if mood, _, depth := m.EffectiveMood(base.Add(21 * time.Minute)); mood != "tender" || depth != 2 {
		t.Fatalf("after one practical turn: %s, depth %d, want tender, 2", mood, depth)
	}
	for i := range 3 { // more than there is to cool
		m.CoolMood(base.Add(time.Duration(22+i) * time.Minute))
	}
	if mood, energy, depth := m.EffectiveMood(base.Add(25 * time.Minute)); mood != "sharp" || energy != "high" || depth != 1 {
		t.Fatalf("cooled down = (%s, %s, %d), want the afternoon's (sharp, high, 1)", mood, energy, depth)
	}

	// Reload from disk preserves all tiers.
	reloaded := memoryIn(dir)
	ctx := reloaded.FormatContext(base.Add(16 * time.Minute))
	for _, want := range []string{"afternoon", "Last spoke: 2m ago", "Core memory", "Built a test site", "turn 14"} {
		if !strings.Contains(ctx, want) {
			t.Fatalf("FormatContext missing %q:\n%s", want, ctx)
		}
	}
}

// A file that is in use at the first start after an update is taken over at a
// later one, whatever was said in between.
func TestAnOlderMemoryInUseIsNotForgotten(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "memory.json")
	if err := os.Mkdir(file, 0o700); err != nil { // nobody can read it now
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 20, 14, 5, 0, 0, time.UTC)
	memoryIn(dir).Record(at, "User", "good morning")
	write := func(text string, when time.Time) {
		t.Helper()
		_ = os.Remove(file)
		if err := os.WriteFile(file, []byte(`{"facts":["likes jazz"],"digest":"`+text+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, when, when); err != nil {
			t.Fatal(err)
		}
	}
	holds := func(want ...string) {
		t.Helper()
		s := memoryIn(dir).FormatContext(at.Add(time.Minute))
		for _, w := range want {
			if !strings.Contains(s, w) {
				t.Errorf("forgot %q:\n%s", w, s)
			}
		}
	}
	write("They talked about Izmir.", at)
	holds("good morning", "Izmir", "jazz")
	// The older Axon was still running, and wrote once more.
	write("They talked about Ankara.", at.Add(time.Second))
	holds("good morning", "Ankara", "jazz")
}

func TestTheTalkGoesOnWhenItCannotBeWrittenDown(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "stream"), 0o700); err != nil { // nobody can write into a folder
		t.Fatal(err)
	}
	m := memoryIn(dir)
	m.Record(time.Now(), "User", "make it blue")
	if _, hot := m.turns(); len(hot) != 1 || hot[0].Text != "make it blue" {
		t.Fatalf("it remembers %v", hot)
	}
}
