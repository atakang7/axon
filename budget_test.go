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

