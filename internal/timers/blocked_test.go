package timers

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

// blocked puts a folder where the file is, which nobody can write into.
func blocked(t *testing.T, file string) {
	t.Helper()
	if err := errors.Join(os.Rename(file, file+".aside"), os.Mkdir(file, 0o700)); err != nil {
		t.Fatal(err)
	}
}

// A reminder that was heard while nothing can be written still comes back, and
// one that was for once does not.
func TestAReminderComesBackWhileNothingCanBeWritten(t *testing.T) {
	file := filepath.Join(t.TempDir(), "stream")
	c := &clock{at: time.Now()}
	s := open(t, file, c)
	if _, err := s.SetEvery(ctx, time.Hour, "drink water", "hour"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(ctx, time.Hour, "pasta"); err != nil {
		t.Fatal(err)
	}
	blocked(t, file)
	c.pass(time.Hour + time.Second)
	if got := rings(s, true); got != "Time's up: drink water. Time's up: pasta." {
		t.Fatalf("first: %q", got)
	}
	for range 2 {
		c.pass(time.Hour)
		if got := rings(s, true); got != "Time's up: drink water." {
			t.Fatalf("an hour later: %q", got)
		}
	}
	again := New(stream.Open(file)) // the voice started anew in this process
	again.now = c.now
	if got := rings(again, true); got != "" {
		t.Fatalf("told again: %q", got)
	}
}
