package qr

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The codes for these were read back by an independent reader (jsQR), as was
// every length up to 106; the sums keep them as they were.
func TestCodesStayReadable(t *testing.T) {
	for text, want := range map[string]string{
		"http://100.101.102.103:19336/phone": "8d43bef3fd5a06e5",
		"https://tailscale.com/download":     "a7c9b13d71204f45",
		"a":                                  "da092632470a33a1",
		"http://[fd7a:115c:a1e0::1]:19336/phone?xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx": "92d8bbfae43e3ade",
	} {
		g, err := Encode(text)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, row := range g {
			for _, on := range row {
				if on {
					b.WriteByte('1')
				} else {
					b.WriteByte('0')
				}
			}
			b.WriteByte('\n')
		}
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))[:16]; got != want {
			t.Errorf("%q changed: %s", text, got)
		}
	}
	if _, err := Encode(strings.Repeat("a", 107)); !errors.Is(err, ErrLong) {
		t.Errorf("a text that does not fit gave %v", err)
	}
}
