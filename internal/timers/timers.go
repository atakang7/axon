// Package timers keeps the user's timers, by the clock on the wall.
// A restart or a computer that slept changes nothing: a timer that ran out
// meanwhile is told as soon as the computer is back.
package timers

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/letters"
	"github.com/atakang7/axon/v2/internal/stream"
)

// Timer is one thing to be reminded of.
type Timer struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	FiresAt time.Time `json:"fires_at"`
	Every   string    `json:"every,omitempty"` // it comes back this Often
	On      string    `json:"on,omitempty"`    // the machine that rings it, while it is on
}

const (
	longest = 366 * 24 * time.Hour
	stale   = 6 * time.Hour // see grace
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

const (
	prefix = "timer/"
	bare   = "timer" // the label of one that is for nothing in particular
)

// Often says how something can come back, for whoever asks for it.
const Often = "minute, hour, day, weekday (Monday to Friday), week, month or year, or several of them: 20 minutes, 2 weeks, 3 months"

// often is what can be read as that. The day is for a month or year that began
// on a day not every month has: the 31st is the last day where there is none.
var often = regexp.MustCompile(`^(?:([1-9]\d{0,2}) )?(minute|hour|day|weekday|week|month|year)s?(?: on day (29|30|31))?$`)

func read(every string) (n int, unit string, day int, ok bool) {
	p := often.FindStringSubmatch(strings.ToLower(strings.TrimSpace(every)))
	if p == nil {
		return 0, "", 0, false
	}
	n, _ = strconv.Atoi(p[1])
	n = max(n, 1)
	day, _ = strconv.Atoi(p[3])
	unit = p[2]
	return n, unit, day, (n == 1 || unit != "weekday") && (day == 0 || unit == "month" || unit == "year")
}

// Known says whether something can come back this often; "" is once.
func Known(every string) bool {
	_, _, _, ok := read(every)
	return every == "" || ok
}

// Settle is how something comes back which is due at the given time first, in
// the one way it is written.
func Settle(every string, first time.Time) string {
	n, unit, day, ok := read(every)
	if !ok {
		return every
	}
	out := unit
	if n > 1 {
		out = fmt.Sprintf("%d %ss", n, unit)
	}
	if unit != "month" && unit != "year" {
		return out
	}
	first = first.Local()
	if day == 0 || onDay(first, 0, day).Day() != first.Day() {
		day = first.Day()
	}
	if day > 28 {
		out += fmt.Sprintf(" on day %d", day)
	}
	return out
}

// onDay is t so many months later, on that day or the month's last.
func onDay(t time.Time, months, day int) time.Time {
	last := time.Date(t.Year(), t.Month()+time.Month(months)+1, 0, 0, 0, 0, 0, time.Local).Day()
	return time.Date(t.Year(), t.Month()+time.Month(months), min(day, last), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.Local)
}

// apart is the time between two of what comes back by the clock, not the
// calendar; 0 for the rest.
func apart(n int, unit string) time.Duration {
	switch unit {
	case "minute":
		return time.Duration(n) * time.Minute
	case "hour":
		return time.Duration(n) * time.Hour
	}
	return 0
}

// Next is the first time after now that something comes back which was due at
// the given time. A day later is the same time on the wall, also when the
// clocks change.
func Next(due, now time.Time, every string) time.Time {
	n, unit, day, ok := read(every)
	if !ok {
		n, unit = 1, "day"
	}
	due = due.Local()
	if d := apart(n, unit); d > 0 {
		return due.Add(d * (max(now.Sub(due), 0)/d + 1))
	}
	if day == 0 {
		day = due.Day()
	}
	for i := n; ; i += n {
		var t time.Time
		switch unit {
		case "week":
			t = due.AddDate(0, 0, 7*i)
		case "month":
			t = onDay(due, i, day)
		case "year":
			t = onDay(due, 12*i, day)
		default:
			t = due.AddDate(0, 0, i)
		}
		if t.After(now) && (unit != "weekday" || !weekend(t)) {
			return t
		}
	}
}

func weekend(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }

// Until is how many seconds from now it is at what a clock says: "21:00" is the
// next time it is nine, "2026-12-24 21:00" that day. Nobody has to count.
func Until(at string, now time.Time, every string) (int, error) {
	at = strings.TrimSpace(at)
	now = now.Local()
	_, unit, _, _ := read(every)
	when, err := time.ParseInLocation("2006-01-02 15:04", strings.Replace(at, "T", " ", 1), time.Local)
	if err != nil {
		clock, cerr := time.Parse("15:04", at)
		if cerr != nil {
			return 0, fmt.Errorf("%q is no time; write 21:00, or 2026-12-24 21:00 for another day", at)
		}
		day := now
		for {
			when = time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, time.Local)
			if when.After(now) && (unit != "weekday" || !weekend(when)) {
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
		return Timer{}, fmt.Errorf("nothing comes back every %q, only every %s", every, Often)
	}
	if d <= 0 || d > longest {
		return Timer{}, errors.New("a timer needs a time between one second and one year")
	}
	if label = strings.Join(strings.Fields(label), " "); label == "" {
		label = bare
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().Round(0)
	t := Timer{Label: label, FiresAt: now.Add(d), On: s.Self, Every: Settle(every, now.Add(d))}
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

func (s *Store) keep(t Timer) error { return s.in.SayUntil(prefix+t.ID, t, kept(t)) }

// kept is when nobody needs to know of a timer any more.
func kept(t Timer) time.Time {
	if t.Every != "" {
		return t.FiresAt.Add(10 * longest) // until it is cancelled
	}
	return t.FiresAt.Add(grace(t))
}

// grace is how long after its time a timer is still told, when no machine was on
// or nobody was there. What it was for is still to be done days later. A bare
// timer helps nobody by then, nor does what comes back soon anyway.
func grace(t Timer) time.Duration {
	n, unit, _, _ := read(t.Every)
	switch d := apart(n, unit); {
	case d > 0:
		return min(stale, d)
	case unit == "day" || unit == "weekday" || t.Every == "" && t.Label == bare:
		return stale
	case unit == "week":
		return 3 * 24 * time.Hour
	}
	return 28 * 24 * time.Hour
}

// told is a timer somebody heard: it is over, or waits for its next time. That
// is so also while it can't be written down, or it would never ring again.
func (s *Store) told(t Timer) {
	if !s.Still(t) {
		return
	}
	if t.Every == "" {
		s.in.Drop(prefix+t.ID, gone(t))
		return
	}
	t.FiresAt = Next(t.FiresAt, s.now(), t.Every)
	s.in.KeepUntil(prefix+t.ID, t, kept(t))
}

// Still says whether this ringing is to be told: the timer was not cancelled or
// moved since, nor told by another machine.
func (s *Store) Still(t Timer) bool {
	var is Timer
	n, ok := s.in.Signal(prefix + t.ID)
	return ok && n.Read(&is) == nil && !is.FiresAt.After(t.FiresAt)
}

// all is every timer that was not told or cancelled, the next to finish first.
func (s *Store) all() []Timer {
	var out []Timer
	for _, n := range s.in.All(prefix) {
		var t Timer
		if n.Read(&t) != nil {
			continue
		}
		still := grace(t)
		if t.Every != "" && s.now().Sub(t.FiresAt) > max(still, stale) {
			t.FiresAt = Next(t.FiresAt, s.now().Add(-still), t.Every)
		}
		if s.now().Sub(t.FiresAt) <= max(still, stale) {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b Timer) int { return a.FiresAt.Compare(b.FiresAt) })
	return out
}

// List is every timer that runs or that nobody heard yet, the next to finish first.
func (s *Store) List(context.Context) ([]Timer, error) {
	now := s.now()
	all := s.all()
	for i, t := range all {
		if t.Every != "" && !t.FiresAt.After(now) {
			all[i].FiresAt = Next(t.FiresAt, now, t.Every)
		}
	}
	return append([]Timer{}, all...), s.in.Err()
}

// Cancel stops the listed timers meant: by ID, by what they are for ("the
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

// Move has the listed timer with this ID ring after d from now instead.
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
	t.Every = Settle(t.Every, t.FiresAt)
	return t, true, s.keep(t)
}

// over ends a timer, on every machine that may still ring it.
func (s *Store) over(t Timer) error { return s.in.Forget(prefix+t.ID, gone(t)) }

// gone is when no machine can still ring a timer that is over.
func gone(t Timer) time.Time {
	if t.Every != "" {
		return t.FiresAt.Add(longest) // a machine that was off that long may still have it
	}
	return t.FiresAt.Add(grace(t))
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
	if t.Label == "" || strings.EqualFold(t.Label, bare) {
		line = "Your timer is done."
	}
	if now.Sub(t.FiresAt) >= late {
		line += " It was due " + When(t.FiresAt, now) + "."
	}
	return line
}

// When says a time that has passed, with the day once it is not today.
func When(at, now time.Time) string {
	at, now = at.Local(), now.Local()
	switch day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local); {
	case !at.Before(day):
		return at.Format("at 15:04")
	case !at.Before(day.AddDate(0, 0, -1)):
		return at.Format("yesterday at 15:04")
	case !at.Before(day.AddDate(0, 0, -6)):
		return at.Format("on Monday at 15:04")
	}
	return at.Format("on 2 January at 15:04")
}

// Means says whether the user's words name this timer: "the pasta timer".
func Means(said, id, label string) bool {
	return strings.TrimSpace(said) != "" && (said == id || name(said) == name(label))
}

// name is a label without the words people add when they speak.
func name(s string) string {
	s = letters.Lower(strings.TrimSpace(s))
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "the "), " timer"))
}
