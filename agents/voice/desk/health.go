package desk

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// VisionChecker analyzes a captured PNG image to answer a visual question.
type VisionChecker func(ctx context.Context, pngPath, question string) (string, error)

// TimerAlertFunc is invoked asynchronously when a user timer/reminder expires.
type TimerAlertFunc func(label string, duration time.Duration)

// TimerStore sets, lists, and cancels countdown timers (either in-memory or
// persisted inside the daemon).
type TimerStore interface {
	Set(duration time.Duration, label string) (ActiveTimer, error)
	List() []ActiveTimer
	Cancel(idOrAll string) int
}

// ActiveTimer describes a live countdown reminder managed by TimerManager.
type ActiveTimer struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	FiresAt time.Time `json:"fires_at"`
}

// TimerManager lets Voice set, list, and cancel spoken timers/reminders
// (e.g. "let's chill for 10 minutes").
type TimerManager struct {
	onFire TimerAlertFunc
	seq    atomic.Int64
	mu     sync.Mutex
	timers map[string]*timerEntry
}

type timerEntry struct {
	info ActiveTimer
	stop *time.Timer
}

func NewTimerManager(onFire TimerAlertFunc) *TimerManager {
	return &TimerManager{
		onFire: onFire,
		timers: map[string]*timerEntry{},
	}
}

func (tm *TimerManager) Set(duration time.Duration, label string) (ActiveTimer, error) {
	if duration <= 0 {
		return ActiveTimer{}, errors.New("duration must be positive")
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = "timer"
	}
	id := fmt.Sprintf("timer-%d", tm.seq.Add(1))
	info := ActiveTimer{
		ID:      id,
		Label:   label,
		FiresAt: time.Now().Add(duration),
	}
	tm.mu.Lock()
	t := time.AfterFunc(duration, func() {
		tm.mu.Lock()
		delete(tm.timers, id)
		tm.mu.Unlock()
		if tm.onFire != nil {
			tm.onFire(label, duration)
		}
	})
	tm.timers[id] = &timerEntry{info: info, stop: t}
	tm.mu.Unlock()
	return info, nil
}

// Cancel stops the timers meant: by ID, by what they are for ("the pasta
// timer"), or all of them.
func (tm *TimerManager) Cancel(idOrAll string) int {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if idOrAll == "" || strings.EqualFold(idOrAll, "all") {
		n := len(tm.timers)
		for k, e := range tm.timers {
			e.stop.Stop()
			delete(tm.timers, k)
		}
		return n
	}
	if e, ok := tm.timers[idOrAll]; ok {
		e.stop.Stop()
		delete(tm.timers, idOrAll)
		return 1
	}
	n, want := 0, timerName(idOrAll)
	for k, e := range tm.timers {
		if timerName(e.info.Label) == want {
			e.stop.Stop()
			delete(tm.timers, k)
			n++
		}
	}
	return n
}

// timerName is a label without the words people add when they speak.
func timerName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "the "), " timer"))
}

// List is every running timer, the next to finish first.
func (tm *TimerManager) List() []ActiveTimer {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	out := make([]ActiveTimer, 0, len(tm.timers))
	for _, e := range tm.timers {
		out = append(out, e.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FiresAt.Before(out[j].FiresAt) })
	return out
}
