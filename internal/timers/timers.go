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
	Every   string    `json:"every,omitempty"` // one of Everies: it comes back
	On      string    `json:"on,omitempty"`    // the machine that rings it, while it is on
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

// Everies is how often something can come back.
var Everies = []string{"hour", "day", "weekday", "week"}

// Known says whether something can come back this often; "" is once.
func Known(every string) bool { return every == "" || slices.Contains(Everies, every) }

// Next is the first time after now that something comes back which was due at
// the given time. A day later is the same time on the wall, also when the
// clocks change.
func Next(due, now time.Time, every string) time.Time {
	for t := due.Local(); ; {
		switch every {
		case "hour":
			t = t.Add(time.Hour)
		case "week":
			t = t.AddDate(0, 0, 7)
		default:
			t = t.AddDate(0, 0, 1)
		}
		weekend := t.Weekday() == time.Saturday || t.Weekday() == time.Sunday
		if t.After(now) && (every != "weekday" || !weekend) {
			return t
		}
	}
}

// Until is how many seconds from now it is at what a clock says: "21:00" is the
// next time it is nine, "2026-12-24 21:00" that day. Nobody has to count.
func Until(at string, now time.Time, every string) (int, error) {
	at = strings.TrimSpace(at)
	now = now.Local()
	when, err := time.ParseInLocation("2006-01-02 15:04", strings.Replace(at, "T", " ", 1), time.Local)
	if err != nil {
		clock, cerr := time.Parse("15:04", at)
		if cerr != nil {
			return 0, fmt.Errorf("%q is no time; write 21:00, or 2026-12-24 21:00 for another day", at)
		}
		day := now
		for {
			when = time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, time.Local)
			weekend := when.Weekday() == time.Saturday || when.Weekday() == time.Sunday
			if when.After(now) && (every != "weekday" || !weekend) {
				break
			}
			day = day.AddDate(0, 0, 1)
		}
	}
	if !when.After(now) {
		return 0, fmt.Errorf("%s is over already", at)
	}
	return int((when.Sub(now) + time.Second - 1) / time.Second), nil
}

// Then is what to add to a time that comes back.
func Then(every string) string {
	if every == "" {
		return ""
	}
	return ", then every " + every
}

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
func (s *Store) Set(ctx context.Context, d time.Duration, label string) (Timer, error) {
	return s.SetEvery(ctx, d, label, "")
}

// SetEvery starts a timer that comes back.
func (s *Store) SetEvery(_ context.Context, d time.Duration, label, every string) (Timer, error) {
	if !Known(every) {
		return Timer{}, fmt.Errorf("nothing comes back every %q, only every %s", every, strings.Join(Everies, ", "))
	}
	if d <= 0 || d > longest {
		return Timer{}, errors.New("a timer needs a time between one second and one year")
	}
	if label = strings.Join(strings.Fields(label), " "); label == "" {
		label = "timer"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().Round(0)
	t := Timer{Label: label, FiresAt: now.Add(d), On: s.Self, Every: every}
	for n := now.UnixMilli(); ; n++ {
		t.ID = fmt.Sprintf("timer-%d", n)
		if _, taken := s.in.Signal(prefix + t.ID); !taken {
			break
		}
	}
	if err := s.keep(t); err != nil {
		return Timer{}, err
	}
	return t, nil
}

func (s *Store) keep(t Timer) error {
	until := t.FiresAt.Add(stale)
	if t.Every != "" {
		until = t.FiresAt.Add(10 * longest) // until it is cancelled
	}
	return s.in.SayUntil(prefix+t.ID, t, until)
}

// told is a timer somebody heard: it is over, or waits for its next time.
func (s *Store) told(t Timer) {
	if t.Every == "" {
		_ = s.over(t)
		return
	}
	var is Timer
	if n, ok := s.in.Signal(prefix + t.ID); !ok || n.Read(&is) != nil || is.FiresAt.After(t.FiresAt) {
		return // cancelled, or told by another machine
	}
	t.FiresAt = Next(t.FiresAt, s.now(), t.Every)
	_ = s.keep(t)
}

// all is every timer that was not told or cancelled, the next to finish first.
func (s *Store) all() []Timer {
	var out []Timer
	for _, n := range s.in.All(prefix) {
		var t Timer
		if n.Read(&t) != nil {
			continue
		}
		if t.Every != "" && s.now().Sub(t.FiresAt) > stale {
			still := stale // a time this long ago is still told
			if t.Every == "hour" {
				still = time.Hour
			}
			t.FiresAt = Next(t.FiresAt, s.now().Add(-still), t.Every)
		}
		if s.now().Sub(t.FiresAt) <= stale {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b Timer) int { return a.FiresAt.Compare(b.FiresAt) })
	return out
}

// List is every running timer, the next to finish first.
func (s *Store) List(context.Context) ([]Timer, error) {
	now := s.now()
	all := s.all()
	for i, t := range all {
		if t.Every != "" && !t.FiresAt.After(now) {
			all[i].FiresAt = Next(t.FiresAt, now, t.Every)
		}
	}
	return append([]Timer{}, slices.DeleteFunc(all, func(t Timer) bool { return !t.FiresAt.After(now) })...), s.in.Err()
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

// Move has the running timer with this ID ring after d from now instead.
func (s *Store) Move(ctx context.Context, id string, d time.Duration) (Timer, bool, error) {
	running, err := s.List(ctx)
	i := slices.IndexFunc(running, func(t Timer) bool { return t.ID == id })
	if err != nil || i < 0 {
		return Timer{}, false, err
	}
	t := running[i]
	if d <= 0 || d > longest {
		return t, false, fmt.Errorf("a timer can't be %v long", d)
	}
	t.FiresAt = s.now().Add(d)
	return t, true, s.keep(t)
}

// over ends a timer, on every machine that may still ring it.
func (s *Store) over(t Timer) error {
	until := t.FiresAt.Add(stale)
	if t.Every != "" {
		until = t.FiresAt.Add(longest) // a machine that was off that long may still have it
	}
	return s.in.Forget(prefix+t.ID, until)
}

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

// at names one ringing of a timer.
func at(t Timer) string { return t.ID + t.FiresAt.UTC().String() }

// ringDue says whether a timer is still to be rung.
func (s *Store) ringDue(ring func(Timer, string, func())) (more bool) {
	now := s.now()
	var due []Timer
	s.mu.Lock()
	for _, t := range s.all() {
		switch {
		case s.rung[at(t)]:
		case t.FiresAt.After(now) || s.Mine != nil && !s.Mine(t.On):
			more = true
		default:
			s.rung[at(t)] = true
			due = append(due, t)
		}
	}
	s.mu.Unlock()
	for _, t := range due {
		ring(t, Line(t, now), func() { s.told(t) })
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
