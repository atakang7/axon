// Package timers keeps the user's timers, by the clock on the wall.
// A restart or a computer that slept changes nothing: a timer that ran out
// meanwhile is told as soon as the computer is back.
package timers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

// Timer is one thing to be reminded of.
type Timer struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	FiresAt time.Time `json:"fires_at"`
	On      string    `json:"on,omitempty"` // the machine that rings it, while it is on
}

const (
	longest = 366 * 24 * time.Hour
	stale   = 6 * time.Hour // ran out this long ago: telling it now helps nobody
	late    = time.Minute   // from here on the user hears when it was due
)

// tick is how often the wall clock is read while a timer runs. A single long
// wait would not do: it stands still while the computer sleeps.
var tick = time.Second

// Store is the timers in what Axon knows.
type Store struct {
	// Self is this machine's name and Mine says whether it rings a timer set
	// on the given one. Without Mine it rings all. Set both before use.
	Self string
	Mine func(on string) bool

	in   *stream.Stream
	now  func() time.Time
	wake chan struct{}

	mu   sync.Mutex
	rung map[string]bool // announced by this process
}

const prefix = "timer/"

// New is the timers kept in the stream.
func New(in *stream.Stream) *Store {
	s := &Store{in: in, now: time.Now, wake: make(chan struct{}, 1), rung: map[string]bool{}}
	in.Listen(prefix, func(stream.Signal) {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	})
	return s
}

// Set starts a timer. It is on disk when Set returns.
func (s *Store) Set(_ context.Context, d time.Duration, label string) (Timer, error) {
	if d <= 0 || d > longest {
		return Timer{}, errors.New("a timer needs a time between one second and one year")
	}
	if label = strings.Join(strings.Fields(label), " "); label == "" {
		label = "timer"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().Round(0)
	t := Timer{Label: label, FiresAt: now.Add(d), On: s.Self}
	for n := now.UnixMilli(); ; n++ {
		t.ID = fmt.Sprintf("timer-%d", n)
		if _, taken := s.in.Signal(prefix + t.ID); !taken {
			break
		}
	}
	if err := s.in.SayUntil(prefix+t.ID, t, t.FiresAt.Add(stale)); err != nil {
		return Timer{}, err
	}
	return t, nil
}

// all is every timer that was not told or cancelled, the next to finish first.
func (s *Store) all() []Timer {
	var out []Timer
	for _, n := range s.in.All(prefix) {
		var t Timer
		if n.Read(&t) == nil && s.now().Sub(t.FiresAt) <= stale {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b Timer) int { return a.FiresAt.Compare(b.FiresAt) })
	return out
}

// List is every running timer, the next to finish first.
func (s *Store) List(context.Context) ([]Timer, error) {
	now := s.now()
	return append([]Timer{}, slices.DeleteFunc(s.all(), func(t Timer) bool { return !t.FiresAt.After(now) })...), s.in.Err()
}

// Cancel stops the running timers meant: by ID, by what they are for ("the
// pasta timer"), or all of them ("all" or nothing).
func (s *Store) Cancel(ctx context.Context, which string) (int, error) {
	all := strings.TrimSpace(which) == "" || strings.EqualFold(strings.TrimSpace(which), "all")
	running, err := s.List(ctx)
	n := 0
	for _, t := range running {
		if err == nil && (all || Means(which, t.ID, t.Label)) {
			if err = s.over(t); err == nil {
				n++
			}
		}
	}
	return n, err
}

// over ends a timer, on every machine that may still ring it.
func (s *Store) over(t Timer) error { return s.in.Forget(prefix+t.ID, t.FiresAt.Add(stale)) }

// Run calls ring once for each timer that runs out, until ctx ends. The timer
// stays on disk until told is called, so one that nobody heard rings again
// after a restart.
func (s *Store) Run(ctx context.Context, ring func(t Timer, line string, told func())) {
	for ctx.Err() == nil {
		var next <-chan time.Time
		if s.ringDue(ring) {
			next = time.After(tick)
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-next:
		}
	}
}

// ringDue says whether a timer is still to be rung.
func (s *Store) ringDue(ring func(Timer, string, func())) (more bool) {
	now := s.now()
	var due []Timer
	s.mu.Lock()
	for _, t := range s.all() {
		switch {
		case s.rung[t.ID]:
		case t.FiresAt.After(now) || s.Mine != nil && !s.Mine(t.On):
			more = true
		default:
			s.rung[t.ID] = true
			due = append(due, t)
		}
	}
	s.mu.Unlock()
	for _, t := range due {
		ring(t, Line(t, now), func() { _ = s.over(t) })
	}
	return more
}

// Line is what a finished timer says.
func Line(t Timer, now time.Time) string {
	line := "Time's up: " + strings.TrimRight(t.Label, ".") + "."
	if t.Label == "" || strings.EqualFold(t.Label, "timer") {
		line = "Your timer is done."
	}
	if now.Sub(t.FiresAt) >= late {
		line += " It was due at " + t.FiresAt.Local().Format("15:04") + "."
	}
	return line
}

// Means says whether the user's words name this timer: "the pasta timer".
func Means(said, id, label string) bool {
	return strings.TrimSpace(said) != "" && (said == id || name(said) == name(label))
}

// name is a label without the words people add when they speak.
func name(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "the "), " timer"))
}
