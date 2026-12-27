package axon

import (
	"strings"
	"testing"
	"time"
)

func TestClockNoteAt(t *testing.T) {
	if got := clockNoteAt(42*time.Second, 6, 0); got != "[clock: 42s elapsed | step 6]" {
		t.Fatalf("got %q", got)
	}
	if got := clockNoteAt(190*time.Second, 20, 0); got != "[clock: 190s elapsed | step 20]" {
		t.Fatalf("expected neutral clock pulse without explicit budget, got %q", got)
	}
	if got := clockNoteAt(9*time.Minute, 18, 0); !strings.Contains(got, "converge:") {
		t.Fatalf("expected converge hint at 9m without budget, got %q", got)
	}
	if got := clockNoteAt(3*time.Minute, 26, 0); !strings.Contains(got, "converge:") {
		t.Fatalf("expected converge hint at step 26 without budget, got %q", got)
	}
	if got := clockNoteAt(13*time.Minute, 20, 0); !strings.Contains(got, "write/finalize") {
		t.Fatalf("expected finalize hint at 13m without budget, got %q", got)
	}
	if got := clockNoteAt(5*time.Minute, 46, 0); !strings.Contains(got, "write/finalize") {
		t.Fatalf("expected finalize hint at step 46 without budget, got %q", got)
	}
	if got := clockNoteAt(260*time.Second, 25, 300*time.Second); !strings.Contains(got, "wrap up now") {
		t.Fatalf("expected wrap up now at 260/300s, got %q", got)
	}
}
