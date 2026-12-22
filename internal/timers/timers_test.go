package timers

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *clock) pass(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

var ctx = context.Background()

func open(t *testing.T, file string, c *clock) *Store {
	t.Helper()
	s := New(stream.Open(file))
	s.now = c.now
	return s
}

// rings is what the user hears at this moment; heard says whether they do.
func rings(s *Store, heard bool) string {
	var lines []string
	s.ringDue(func(_ Timer, line string, told func()) {
		lines = append(lines, line)
		if heard {
			told()
		}
	})
	return strings.Join(lines, " ")
}

func TestATimerSurvivesRestartsAndSleep(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sub", "stream")
	c := &clock{at: time.Now()}
	due := c.at.Add(10 * time.Minute).Format("15:04")
	s := open(t, file, c)
	if _, err := s.Set(ctx, 10*time.Minute, "  pasta "); err != nil {
		t.Fatal(err)
	}
	c.pass(9 * time.Minute)
	if got := rings(s, true); got != "" {
		t.Fatalf("too early: %q", got)
	}
	s = open(t, file, c) // restarted, and the computer slept through it
	c.pass(31 * time.Minute)
	if got := rings(s, false); got != "Time's up: pasta. It was due at "+due+"." {
		t.Fatalf("after sleep: %q", got)
	}
	if got := rings(s, false); got != "" {
		t.Fatalf("rang twice: %q", got)
	}
	s = open(t, file, c) // nobody had heard it
	if got := rings(s, true); !strings.HasPrefix(got, "Time's up: pasta.") {
		t.Fatalf("lost: %q", got)
	}
	if got := rings(open(t, file, c), true); got != "" {
		t.Fatalf("told again: %q", got)
	}
	_, _ = s.Set(ctx, time.Minute, "")
	c.pass(7 * time.Hour)
	if got := rings(open(t, file, c), true); got != "" {
		t.Fatalf("hours too late: %q", got)
	}
}

// People cancel a timer by what it is for, and hear the next one first.
func TestTimersAreCancelledByName(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "t.json"), &clock{at: time.Now()})
	for i, label := range []string{"Laundry", "Pasta", "Tea", "Bread", "Eggs"} {
		if x, err := s.Set(ctx, time.Duration(10-i)*time.Hour, label); err != nil || x.Label != label || x.ID == "" {
			t.Fatal(x, err)
		}
	}
	list := func() string {
		all, err := s.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, x := range all {
			names = append(names, x.Label)
		}
		return strings.Join(names, " ")
	}
	if got := list(); got != "Eggs Bread Tea Pasta Laundry" {
		t.Errorf("order: %s", got)
	}
	if n, err := s.Cancel(ctx, "the pasta timer"); n != 1 || err != nil {
		t.Errorf("cancelled %d, %v", n, err)
	}
	if n, _ := s.Cancel(ctx, "car"); n != 0 || list() != "Eggs Bread Tea Laundry" {
		t.Errorf("an unknown name cancelled %d", n)
	}
	if n, _ := s.Cancel(ctx, ""); n != 4 || list() != "" {
		t.Errorf("all cancelled %d", n)
	}
	if _, err := s.Set(ctx, 0, "x"); err == nil {
		t.Error("a timer without a time was taken")
	}
}

func TestRunRingsATimerSetWhileItWaits(t *testing.T) {
	s := New(stream.Open(filepath.Join(t.TempDir(), "stream")))
	run, stop := context.WithCancel(ctx)
	rang, done := make(chan string, 4), make(chan struct{})
	go func() {
		s.Run(run, func(_ Timer, line string, told func()) { told(); rang <- line })
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	_, _ = s.Set(ctx, 50*time.Millisecond, "timer")
	select {
	case got := <-rang:
		if got != "Your timer is done." || time.Since(start) < 50*time.Millisecond {
			t.Errorf("%q after %s", got, time.Since(start))
		}
	case <-time.After(5 * time.Second):
		t.Error("never rang")
	}
	stop()
	<-done
}
