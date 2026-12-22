package axon

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNoTextIsCutInsideALetter(t *testing.T) {
	s := "x" + strings.Repeat("ğ", 50)
	for n := 5; n < 9; n++ {
		if a, b := clipTelemetry(s, n), short(s, n); !utf8.ValidString(a) || !utf8.ValidString(b) {
			t.Errorf("%d: %q %q", n, a, b)
		}
	}
}
