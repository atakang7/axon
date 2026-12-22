package voice

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTwoMachinesHoldOneConversation(t *testing.T) {
	now := time.Now()
	a, b := testMemory(t), testMemory(t)
	swap := func() {
		t.Helper()
		for range 2 {
			x, _ := a.known.Take()
			y, _ := b.known.Take()
			if a.known.Merge("b", y) != nil || b.known.Merge("a", x) != nil {
				t.Fatal("no merge")
			}
		}
		x, _ := a.known.Take()
		y, _ := b.known.Take()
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
	pending, hot := b.turns()
	if len(pending) != 0 || len(hot) != hotWindowCap || !strings.Contains(b.FormatContext(now), "They counted.") || len(b.facts()) != 1 {
		t.Errorf("b knows %d+%d turns, %q", len(pending), len(hot), b.FormatContext(now))
	}
}

// Between the last few turns and the summary there is no blind spot.
func TestNothingFallsBetweenTurnsAndDigest(t *testing.T) {
	m := testMemory(t)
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
