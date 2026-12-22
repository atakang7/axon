// Package timers keeps the user's timers in a file, by the clock on the wall.
// A restart or a computer that slept changes nothing: a timer that ran out
// meanwhile is told as soon as the computer is back.
package timers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Timer is one thing to be reminded of.
type Timer struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	FiresAt time.Time `json:"fires_at"`
}

const (
	longest = 366 * 24 * time.Hour
	stale   = 6 * time.Hour // ran out this long ago: telling it now helps nobody
	late    = time.Minute   // from here on the user hears when it was due
)

// tick is how often the wall clock is read while a timer runs. A single long
// wait would not do: it stands still while the computer sleeps.
var tick = time.Second

// Store holds the timers of one computer.
type Store struct {
	file string
	now  func() time.Time
	wake chan struct{}

	mu   sync.Mutex
	all  []Timer         // running, or run out and not told yet
	rung map[string]bool // announced by this process
}

// Open reads the timers kept in file. One that cannot be read is an error, so
// that the next save does not wipe it.
func Open(file string) (*Store, error) {
	s := &Store{file: file, now: time.Now, wake: make(chan struct{}, 1), rung: map[string]bool{}}
	data, err := atomicfile.Read(file)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(data, &s.all) != nil {
		s.all = nil
		_ = os.Rename(file, file+".broken")
	}
	return s, nil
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
	t := Timer{Label: label, FiresAt: now.Add(d)}
	for n := now.UnixMilli(); t.ID == "" || s.has(t.ID); n++ {
		t.ID = fmt.Sprintf("timer-%d", n)
	}
	if err := s.save(append(s.all[:len(s.all):len(s.all)], t)); err != nil {
		return Timer{}, err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return t, nil
}

// List is every running timer, the next to finish first.
func (s *Store) List(context.Context) ([]Timer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	out := []Timer{}
	for _, t := range s.all {
		if t.FiresAt.After(now) {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].FiresAt.Before(out[j].FiresAt) })
	return out, nil
}

// Cancel stops the running timers meant: by ID, by what they are for ("the
// pasta timer"), or all of them ("all" or nothing).
func (s *Store) Cancel(_ context.Context, which string) (int, error) {
	all := strings.TrimSpace(which) == "" || strings.EqualFold(strings.TrimSpace(which), "all")
	want := name(which)
	return s.drop(func(t Timer) bool {
		return t.FiresAt.After(s.now()) && (all || t.ID == which || name(t.Label) == want)
	})
}

// Run calls ring once for each timer that runs out, until ctx ends. The timer
// stays on disk until told is called, so one that nobody heard rings again
// after a restart.
func (s *Store) Run(ctx context.Context, ring func(t Timer, line string, told func())) {
	for ctx.Err() == nil {
		s.ringDue(ring)
		var next <-chan time.Time
		if s.waiting() {
			next = time.After(tick)
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-next:
		}
	}
}

func (s *Store) ringDue(ring func(Timer, string, func())) {
	now := s.now()
	_, _ = s.drop(func(t Timer) bool { return now.Sub(t.FiresAt) > stale })
	s.mu.Lock()
	var due []Timer
	for _, t := range s.all {
		if !t.FiresAt.After(now) && !s.rung[t.ID] {
			s.rung[t.ID] = true
			due = append(due, t)
		}
	}
	s.mu.Unlock()
	sort.SliceStable(due, func(i, j int) bool { return due[i].FiresAt.Before(due[j].FiresAt) })
	for _, t := range due {
		ring(t, Line(t, now), func() {
			_, _ = s.drop(func(x Timer) bool { return x.ID == t.ID })
		})
	}
}

func (s *Store) waiting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.all) > len(s.rung)
}

func (s *Store) has(id string) bool {
	for _, t := range s.all {
		if t.ID == id {
			return true
		}
	}
	return false
}

// drop removes timers and says how many.
func (s *Store) drop(gone func(Timer) bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keep []Timer
	var ids []string
	for _, t := range s.all {
		if gone(t) {
			ids = append(ids, t.ID)
		} else {
			keep = append(keep, t)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := s.save(keep); err != nil {
		return 0, err
	}
	for _, id := range ids {
		delete(s.rung, id)
	}
	return len(ids), nil
}

// save puts timers on disk first, then in memory. The caller holds the lock.
func (s *Store) save(all []Timer) error {
	data, err := json.Marshal(all)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(s.file), 0o700)
	}
	if err == nil {
		err = atomicfile.Write(s.file, data, 0o600)
	}
	if err == nil {
		s.all = all
	}
	return err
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

// name is a label without the words people add when they speak.
func name(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "the "), " timer"))
}
