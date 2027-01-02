// Package timers keeps countdowns that outlive a restart and a sleeping laptop.
package timers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/daemon/internal/atomicfile"
)

// Timer is one countdown that runs.
type Timer struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	FiresAt time.Time `json:"fires_at"`
}

type kept struct {
	Timer
	Duration time.Duration `json:"duration"`
}

type timerFile struct {
	Seq    int64  `json:"seq"`
	Timers []kept `json:"timers,omitempty"`
}

// Timers keeps active timers in a file and watches the wall clock
// (stripping Go's monotonic clock reading), so timers survive Voice or daemon
// restarts, fire immediately when a sleeping laptop wakes past FiresAt, and
// announce once through the daemon's feedback.Router to Voice.
type Timers struct {
	file   string
	onFire func(label string, d time.Duration)
	Now    func() time.Time
	Tick   time.Duration

	mu     sync.Mutex
	seq    int64
	timers map[string]kept
	wake   chan struct{}
}

// Open loads any unfinished timers from file and prepares a
// wall-clock watcher.
func Open(file string, onFire func(label string, d time.Duration)) *Timers {
	pt := &Timers{
		file:   file,
		onFire: onFire,
		Now:    time.Now,
		Tick:   500 * time.Millisecond,
		timers: map[string]kept{},
		wake:   make(chan struct{}, 1),
	}
	if file != "" {
		if b, err := atomicfile.Read(file); err == nil && len(b) > 0 {
			var tf timerFile
			if json.Unmarshal(b, &tf) == nil {
				pt.seq = tf.Seq
				for _, t := range tf.Timers {
					pt.timers[t.ID] = t
				}
			}
		}
	}
	return pt
}

func (pt *Timers) wallNow() time.Time {
	fn := pt.Now
	if fn == nil {
		fn = time.Now
	}
	// Round(0) strips the monotonic clock reading so comparisons use real wall time
	// even after OS suspend/hibernate.
	return fn().Round(0)
}

func (pt *Timers) Set(duration time.Duration, label string) (Timer, error) {
	if duration <= 0 {
		return Timer{}, errors.New("duration must be positive")
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = "timer"
	}
	now := pt.wallNow()

	pt.mu.Lock()
	pt.seq++
	id := fmt.Sprintf("timer-%d", pt.seq)
	entry := kept{
		Timer: Timer{
			ID:      id,
			Label:   label,
			FiresAt: now.Add(duration).Round(0),
		},
		Duration: duration,
	}
	pt.timers[id] = entry
	pt.saveLocked()
	pt.mu.Unlock()

	select {
	case pt.wake <- struct{}{}:
	default:
	}
	return entry.Timer, nil
}

func (pt *Timers) Cancel(idOrAll string) int {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	if idOrAll == "" || strings.EqualFold(idOrAll, "all") {
		n := len(pt.timers)
		clear(pt.timers)
		if n > 0 {
			pt.saveLocked()
		}
		return n
	}
	if _, ok := pt.timers[idOrAll]; ok {
		delete(pt.timers, idOrAll)
		pt.saveLocked()
		return 1
	}
	n, want := 0, timerName(idOrAll)
	for k, e := range pt.timers {
		if timerName(e.Label) == want {
			delete(pt.timers, k)
			n++
		}
	}
	if n > 0 {
		pt.saveLocked()
	}
	return n
}

func (pt *Timers) List() []Timer {
	pt.mu.Lock()
	out := make([]Timer, 0, len(pt.timers))
	for _, e := range pt.timers {
		out = append(out, e.Timer)
	}
	pt.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].FiresAt.Before(out[j].FiresAt) })
	return out
}

// Run watches the wall clock and fires due timers until ctx is cancelled.
func (pt *Timers) Run(ctx context.Context) {
	tick := pt.Tick
	if tick <= 0 {
		tick = 500 * time.Millisecond
	}
	pt.CheckDue()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-pt.wake:
			pt.CheckDue()
		case <-ticker.C:
			pt.CheckDue()
		}
	}
}

// CheckDue fires and removes every timer whose wall-clock FiresAt has arrived.
func (pt *Timers) CheckDue() {
	now := pt.wallNow()
	var due []kept

	pt.mu.Lock()
	for id, e := range pt.timers {
		if !now.Before(e.FiresAt.Round(0)) {
			due = append(due, e)
			delete(pt.timers, id)
		}
	}
	if len(due) > 0 {
		// Save before announcing so a crash never announces the same timer twice.
		pt.saveLocked()
	}
	pt.mu.Unlock()

	if len(due) == 0 || pt.onFire == nil {
		return
	}
	sort.Slice(due, func(i, j int) bool { return due[i].FiresAt.Before(due[j].FiresAt) })
	for _, e := range due {
		pt.onFire(e.Label, e.Duration)
	}
}

func (pt *Timers) saveLocked() {
	if pt.file == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(pt.file), 0o700)
	tf := timerFile{
		Seq:    pt.seq,
		Timers: make([]kept, 0, len(pt.timers)),
	}
	for _, e := range pt.timers {
		tf.Timers = append(tf.Timers, e)
	}
	sort.Slice(tf.Timers, func(i, j int) bool { return tf.Timers[i].FiresAt.Before(tf.Timers[j].FiresAt) })
	if b, err := json.MarshalIndent(tf, "", "  "); err == nil {
		_ = atomicfile.Write(pt.file, b, 0o600)
	}
}

// ServeHTTP exposes GET /v1/timers, POST /v1/timers, and DELETE /v1/timers on
// the daemon so Voice, Phone, and CLI all share one durable wall-clock store.
func (pt *Timers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pt.List())
	case http.MethodPost:
		var in struct {
			DurationMs int64  `json:"duration_ms"`
			Seconds    int    `json:"seconds"`
			Label      string `json:"label"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in) != nil {
			http.Error(w, "invalid timer JSON", http.StatusBadRequest)
			return
		}
		dur := time.Duration(in.DurationMs) * time.Millisecond
		if dur <= 0 && in.Seconds > 0 {
			dur = time.Duration(in.Seconds) * time.Second
		}
		info, err := pt.Set(dur, in.Label)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(info)
	case http.MethodDelete:
		target := r.URL.Query().Get("target")
		n := pt.Cancel(target)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int{"cancelled": n})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func timerName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "the "), " timer"))
}

// Line is what a finished timer says.
func Line(label string) string {
	if label = strings.TrimSpace(label); label == "" || strings.EqualFold(label, "timer") {
		return "Your timer is done."
	}
	return "Time's up: " + label + "."
}
