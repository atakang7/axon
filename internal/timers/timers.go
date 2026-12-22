// Package timers keeps the user's timers in a file, by the clock on the wall.
// A restart or a computer that slept changes nothing: a timer that ran out
// meanwhile is told as soon as the computer is back.
package timers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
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

// Store holds the timers of one computer.
type Store struct {
	// Self is this machine's name and Mine says whether it rings a timer set
	// on the given one. Without Mine it rings all. Set both before use.
	Self string
	Mine func(on string) bool

	file string
	now  func() time.Time
	wake chan struct{}

	mu   sync.Mutex
	all  []Timer              // running, or run out and not told yet
	over map[string]time.Time // told or cancelled, by ID
	rung map[string]bool      // announced by this process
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
	if data = bytes.TrimSpace(data); bytes.HasPrefix(data, []byte("[")) { // before there was more than one machine
		err = json.Unmarshal(data, &s.all)
	} else {
		var k kept
		err = json.Unmarshal(data, &k)
		s.all, s.over = k.Timers, k.Over
	}
	if err != nil {
		s.all, s.over = nil, nil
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
	t := Timer{Label: label, FiresAt: now.Add(d), On: s.Self}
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
	return s.drop(func(t Timer) bool {
		return t.FiresAt.After(s.now()) && (all || Means(which, t.ID, t.Label))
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
		if !t.FiresAt.After(now) && !s.rung[t.ID] && (s.Mine == nil || s.Mine(t.On)) {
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
	over := maps.Clone(s.over)
	if over == nil {
		over = map[string]time.Time{}
	}
	for _, id := range ids {
		over[id] = s.now()
	}
	if err := s.saveBoth(keep, over); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// save puts timers on disk first, then in memory. The caller holds the lock.
func (s *Store) save(all []Timer) error { return s.saveBoth(all, s.over) }

// kept is the file, and what the user's machines tell each other.
type kept struct {
	Timers []Timer              `json:"timers"`
	Over   map[string]time.Time `json:"over,omitempty"`
}

// remember is how long a finished timer is known, so that a machine that was
// off meanwhile does not ring it again.
const remember = longest + 30*24*time.Hour

func (s *Store) saveBoth(all []Timer, over map[string]time.Time) error {
	maps.DeleteFunc(over, func(_ string, at time.Time) bool { return s.now().Sub(at) > remember })
	data, err := json.Marshal(kept{all, over})
	if err == nil {
		err = os.MkdirAll(filepath.Dir(s.file), 0o700)
	}
	if err == nil {
		err = atomicfile.Write(s.file, data, 0o600)
	}
	if err == nil {
		s.all, s.over = all, over
		for id := range s.rung {
			if !s.has(id) {
				delete(s.rung, id)
			}
		}
	}
	return err
}

// Take is this machine's timers for the user's other ones.
func (s *Store) Take() (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return json.Marshal(kept{s.all, s.over})
}

// Merge takes in another machine's timers, and those it finished.
func (s *Store) Merge(_ string, theirs json.RawMessage) error {
	var k kept
	if err := json.Unmarshal(theirs, &k); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	over, changed := maps.Clone(s.over), false
	if over == nil {
		over = map[string]time.Time{}
	}
	for id, at := range k.Over {
		if _, ok := over[id]; !ok && s.now().Sub(at) <= remember {
			over[id], changed = at, true
		}
	}
	var all []Timer
	for _, t := range s.all {
		if _, done := over[t.ID]; !done {
			all = append(all, t)
		}
	}
	for _, t := range k.Timers {
		if _, done := over[t.ID]; !done && t.ID != "" && !s.has(t.ID) && s.now().Sub(t.FiresAt) <= stale {
			all, changed = append(all, t), true
		}
	}
	if !changed {
		return nil
	}
	if err := s.saveBoth(all, over); err != nil {
		return err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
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
