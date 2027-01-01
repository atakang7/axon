package node

import (
	"strings"
	"testing"
)

func TestBoundedBuffer(t *testing.T) {
	b := NewBoundedBuffer(10)
	_, _ = b.Write([]byte("12345"))
	if b.Truncated() || b.String() != "12345" {
		t.Fatalf("got (%q, %v)", b.String(), b.Truncated())
	}
	_, _ = b.Write([]byte("67890abcdef"))
	if !b.Truncated() {
		t.Fatal("expected Truncated() == true")
	}
	if got := b.String(); got != "7890abcdef" || len(got) != 10 {
		t.Fatalf("got %q (len %d), want 7890abcdef", got, len(got))
	}
	// Single write larger than cap.
	_, _ = b.Write([]byte(strings.Repeat("x", 50) + "END"))
	if got := b.String(); got != "xxxxxxxEND" {
		t.Fatalf("large write got %q", got)
	}
}
