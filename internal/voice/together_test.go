package voice

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTwoMachinesHoldOneConversation(t *testing.T) {
	now := time.Now()
	a, b := LoadCompanionMemory(t.TempDir()), LoadCompanionMemory(t.TempDir())
	swap := func() {
		t.Helper()
		for range 2 {
			x, _ := a.Take()
			y, _ := b.Take()
			if a.Merge("b", y) != nil || b.Merge("a", x) != nil {
				t.Fatal("no merge")
			}
		}
		x, _ := a.Take()
		y, _ := b.Take()
		if string(x) != string(y) {
			t.Fatalf("they differ:\n%s\n%s", x, y)
		}
	}
	a.Record(now, "User", "one")
	b.Record(now.Add(time.Second), "User", "two")
	a.Record(now.Add(2*time.Second), "User", "three")
	swap()
	var said []string
	for _, turn := range b.RecentTurns() {
		said = append(said, turn.Text)
	}
	if !reflect.DeepEqual(said, []string{"one", "two", "three"}) {
		t.Fatalf("b remembers %q", said)
	}

	// What one has folded away does not come back from the other.
	for i := range 14 {
		a.Record(now.Add(time.Duration(10+i)*time.Second), "User", strings.Repeat("x", i+1))
	}
	swap()
	if _, ok := a.FoldPrompt(); !ok {
		t.Fatal("nothing to fold")
	}
	a.ApplyFold("They counted.", []string{"likes x"})
	swap()
	if len(b.PendingFold) != 0 || b.Digest != "They counted." || len(b.Facts) != 1 || len(b.RecentTurns()) != hotWindowCap {
		raw, _ := json.Marshal(b.memoryState)
		t.Errorf("b has %s", raw)
	}
}

// Between the last few turns and the summary there is no blind spot.
func TestNothingFallsBetweenTurnsAndDigest(t *testing.T) {
	m := LoadCompanionMemory(t.TempDir())
	now := time.Now()
	m.Record(now, "User", "my sister is Ada")
	for i := range hotWindowCap + foldBatchMin - 1 {
		m.Record(now.Add(time.Duration(i+1)*time.Second), "User", "hello")
		if !strings.Contains(m.FormatContext(now), "Ada") {
			t.Fatalf("forgotten after %d more turns", i+1)
		}
	}
	if p, ok := m.FoldPrompt(); !ok || !strings.Contains(p, "Ada") {
		t.Error("and it is not being summed up either")
	}
}
