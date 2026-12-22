package together

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Awake remembers how much of the last week this machine was on. That is what
// makes one fit to stand in for another, and nobody has to say it: a machine
// in the cupboard and a laptop find out which of them they are.
type Awake struct {
	File string

	mu    sync.Mutex
	read  bool
	days  map[string]time.Duration // by date
	last  time.Time
	saved time.Time
	now   func() time.Time // nil for the clock
}

const (
	week     = 7
	nap      = 2 * time.Minute // not asked for this long: it slept
	saveLate = 10 * time.Minute
)

// Always is the level of a machine that is hardly ever off.
const Always = 7

// Level is from 1, new here or mostly off, to 8, never off. It is coarse, so
// that two machines alike do not keep handing work to each other. Asking is
// what counts the time.
func (a *Awake) Level() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if a.now != nil {
		now = a.now()
	}
	now = now.UTC().Round(0) // the clock on the wall: the other one stands still in sleep
	if !a.read {
		a.read, a.saved = true, now
		if raw, err := atomicfile.Read(a.File); err == nil {
			_ = json.Unmarshal(raw, &a.days)
		}
		if a.days == nil {
			a.days = map[string]time.Duration{}
		}
	}
	if d := now.Sub(a.last); d > 0 && d < nap {
		a.days[now.Format(time.DateOnly)] += d
	}
	a.last = now
	first := now.AddDate(0, 0, -week).Format(time.DateOnly)
	var on time.Duration
	for day, d := range a.days {
		if day < first {
			delete(a.days, day)
			continue
		}
		on += d
	}
	if d := now.Sub(a.saved); d >= saveLate || d < 0 {
		a.saved = now
		if raw, err := json.Marshal(a.days); err == nil {
			_ = atomicfile.Write(a.File, raw, 0o600)
		}
	}
	return 1 + min(int(on/(24*time.Hour)), week)
}
