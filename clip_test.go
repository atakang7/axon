package axon

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNoTextIsCutInsideALetter(t *testing.T) {
	s := "x" + strings.Repeat("ğ", 50)
	for n := 5; n < 9; n++ {
		if a := short(s, n); !utf8.ValidString(a) {
			t.Errorf("%d: %q", n, a)
		}
	}
}
