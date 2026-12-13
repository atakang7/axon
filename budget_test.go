package axon

import (
	"strings"
	"testing"
	"time"
)

func TestBudgetNoteAt(t *testing.T) {
	m := time.Minute
	cases := []struct {
		used, budget time.Duration
		want         string
	}{
		{5 * m, 0, ""},
		{5 * m, 30 * m, "[time: 5m of 30m used]"},
		{23 * m, 30 * m, "Stop improving"},
		{27 * m, 30 * m, "Write the report now"},
	}
	for _, c := range cases {
		got := timeNoteAt(c.used, c.budget)
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("timeNoteAt(%v, %v) = %q, want %q", c.used, c.budget, got, c.want)
		}
	}
}

func TestClockNoteAt(t *testing.T) {
	if got := clockNoteAt(42*time.Second, 6, 0); got != "[clock: 42s elapsed | step 6]" {
		t.Fatalf("got %q", got)
	}
	if got := clockNoteAt(100*time.Second, 12, 0); !strings.Contains(got, "pace check") {
		t.Fatalf("expected pace check at 100s, got %q", got)
	}
	if got := clockNoteAt(190*time.Second, 20, 0); !strings.Contains(got, "time high") {
		t.Fatalf("expected time high at 190s, got %q", got)
	}
	if got := clockNoteAt(260*time.Second, 25, 300*time.Second); !strings.Contains(got, "wrap up now") {
		t.Fatalf("expected wrap up now at 260/300s, got %q", got)
	}
}
