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

func TestOversizedWrite(t *testing.T) {
	big := strings.Repeat("x\n", 500)
	if oversizedWrite("a/b.js", big) == "" {
		t.Error("500-line js write allowed")
	}
	if oversizedWrite("a/b.json", big) != "" {
		t.Error("json write refused")
	}
	if oversizedWrite("a/b.go", "package a\n") != "" {
		t.Error("small write refused")
	}
}
