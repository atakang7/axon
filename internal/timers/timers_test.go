package timers

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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
	s, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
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
	file := filepath.Join(t.TempDir(), "sub", "timers.json")
	c := &clock{at: time.Date(2026, 5, 4, 14, 0, 0, 0, time.Local)}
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
	if got := rings(s, false); got != "Time's up: pasta. It was due at 14:10." {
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
	srv := httptest.NewServer(s)
	defer srv.Close()
	cl := Client{BaseURL: srv.URL}
	for i, label := range []string{"Laundry", "Pasta", "Tea", "Bread", "Eggs"} {
		if x, err := cl.Set(ctx, time.Duration(10-i)*time.Hour, label); err != nil || x.Label != label || x.ID == "" {
			t.Fatal(x, err)
		}
	}
	list := func() string {
		all, err := cl.List(ctx)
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
	if n, err := cl.Cancel(ctx, "the pasta timer"); n != 1 || err != nil {
		t.Errorf("cancelled %d, %v", n, err)
	}
	if n, _ := cl.Cancel(ctx, "car"); n != 0 || list() != "Eggs Bread Tea Laundry" {
		t.Errorf("an unknown name cancelled %d", n)
	}
	if n, _ := cl.Cancel(ctx, ""); n != 4 || list() != "" {
		t.Errorf("all cancelled %d", n)
	}
	if _, err := cl.Set(ctx, 0, "x"); err == nil {
		t.Error("a timer without a time was taken")
	}
	srv.Close()
	if _, err := cl.List(ctx); err == nil || !strings.Contains(err.Error(), "not") {
		t.Errorf("no daemon: %v", err)
	}
}

func TestRunRingsATimerSetWhileItWaits(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.json"))
	if err != nil {
		t.Fatal(err)
	}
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

func TestABrokenFileIsKeptAside(t *testing.T) {
	file := filepath.Join(t.TempDir(), "t.json")
	_ = os.WriteFile(file, []byte("{half"), 0o600)
	s := open(t, file, &clock{at: time.Now()})
	if _, err := s.Set(ctx, time.Hour, "tea"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file + ".broken"); string(b) != "{half" {
		t.Errorf("lost: %q", b)
	}
}
