package launcher

import "testing"

func TestOlderThan(t *testing.T) {
	for _, c := range []struct {
		cur, rel string
		want     bool
	}{
		{"v2.17.18", "v2.17.19", true},
		{"v2.17.9", "v2.17.10", true},
		{"v2.17.19", "v2.17.19", false},
		{"v2.17.20", "v2.17.19", false},
		{"v3.0.0", "v2.17.19", false},
		{"v2.17.19+dirty", "v2.17.19", false},
		// Built from main: up to the next release, never back to the last one.
		{"v2.17.19-0.20261213183611-bff4a7cfae55", "v2.17.18", false},
		{"v2.17.19-0.20261213183611-bff4a7cfae55", "v2.17.19", true},
		{"v2.17.19-0.20261213183611-bff4a7cfae55+dirty", "v2.17.19", true},
		{"dev", "v2.17.19", true},
	} {
		if got := olderThan(c.cur, c.rel); got != c.want {
			t.Errorf("olderThan(%q, %q) = %v", c.cur, c.rel, got)
		}
	}
}
