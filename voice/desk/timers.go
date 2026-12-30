package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

type persistedTimer struct {
	ActiveTimer
	Duration time.Duration `json:"duration"`
}

type timerFile struct {
	Seq    int64            `json:"seq"`
	Timers []persistedTimer `json:"timers,omitempty"`
}

// PersistentTimers keeps active timers in a file and watches the wall clock
// (stripping Go's monotonic clock reading), so timers survive Voice or daemon
// restarts, fire immediately when a sleeping laptop wakes past FiresAt, and
// announce once through the daemon's feedback.Router to Voice or Phone.
type PersistentTimers struct {
	file   string
	onFire TimerAlertFunc
	Now    func() time.Time
	Tick   time.Duration

	mu     sync.Mutex
	seq    int64
	timers map[string]persistedTimer
	wake   chan struct{}
}

// NewPersistentTimers loads any unfinished timers from file and prepares a
// wall-clock watcher.
func NewPersistentTimers(file string, onFire TimerAlertFunc) *PersistentTimers {
	pt := &PersistentTimers{
		file:   file,
		onFire: onFire,
		Now:    time.Now,
		Tick:   500 * time.Millisecond,
		timers: map[string]persistedTimer{},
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

func (pt *PersistentTimers) wallNow() time.Time {
	fn := pt.Now
	if fn == nil {
		fn = time.Now
	}
	// Round(0) strips the monotonic clock reading so comparisons use real wall time
	// even after OS suspend/hibernate.
	return fn().Round(0)
}

func (pt *PersistentTimers) Set(duration time.Duration, label string) (ActiveTimer, error) {
	if duration <= 0 {
		return ActiveTimer{}, errors.New("duration must be positive")
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = "timer"
	}
	now := pt.wallNow()

	pt.mu.Lock()
	pt.seq++
	id := fmt.Sprintf("timer-%d", pt.seq)
	entry := persistedTimer{
		ActiveTimer: ActiveTimer{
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
	return entry.ActiveTimer, nil
}

func (pt *PersistentTimers) Cancel(idOrAll string) int {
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

func (pt *PersistentTimers) List() []ActiveTimer {
	pt.mu.Lock()
	out := make([]ActiveTimer, 0, len(pt.timers))
	for _, e := range pt.timers {
		out = append(out, e.ActiveTimer)
	}
	pt.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].FiresAt.Before(out[j].FiresAt) })
	return out
}

// Run watches the wall clock and fires due timers until ctx is cancelled.
func (pt *PersistentTimers) Run(ctx context.Context) {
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
func (pt *PersistentTimers) CheckDue() {
	now := pt.wallNow()
	var due []persistedTimer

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

func (pt *PersistentTimers) saveLocked() {
	if pt.file == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(pt.file), 0o700)
	tf := timerFile{
		Seq:    pt.seq,
		Timers: make([]persistedTimer, 0, len(pt.timers)),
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
func (pt *PersistentTimers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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

// RemoteTimers delegates Set, List, and Cancel to the local daemon's /v1/timers
// endpoint, falling back to Fallback only when the daemon cannot be reached.
type RemoteTimers struct {
	BaseURL  string
	Token    string
	HTTP     *http.Client
	Fallback TimerStore
}

func (rt *RemoteTimers) client() *http.Client {
	if rt.HTTP != nil {
		return rt.HTTP
	}
	return &http.Client{Timeout: 3 * time.Second}
}

func (rt *RemoteTimers) Set(duration time.Duration, label string) (ActiveTimer, error) {
	if duration <= 0 {
		return ActiveTimer{}, errors.New("duration must be positive")
	}
	body, _ := json.Marshal(map[string]any{
		"duration_ms": duration.Milliseconds(),
		"label":       label,
	})
	req, err := rt.newReq(http.MethodPost, "/v1/timers", bytes.NewReader(body))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, derr := rt.client().Do(req); derr == nil {
			defer resp.Body.Close()
			if resp.StatusCode >= 300 {
				msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
				return ActiveTimer{}, errors.New(strings.TrimSpace(string(msg)))
			}
			var out ActiveTimer
			if json.NewDecoder(resp.Body).Decode(&out) == nil {
				return out, nil
			}
		}
	}
	if rt.Fallback != nil {
		return rt.Fallback.Set(duration, label)
	}
	return ActiveTimer{}, errors.New("timer daemon unreachable")
}

func (rt *RemoteTimers) List() []ActiveTimer {
	req, err := rt.newReq(http.MethodGet, "/v1/timers", nil)
	if err == nil {
		if resp, derr := rt.client().Do(req); derr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var out []ActiveTimer
				if json.NewDecoder(resp.Body).Decode(&out) == nil {
					return out
				}
			}
		}
	}
	if rt.Fallback != nil {
		return rt.Fallback.List()
	}
	return nil
}

func (rt *RemoteTimers) Cancel(idOrAll string) int {
	req, err := rt.newReq(http.MethodDelete, "/v1/timers?target="+url.QueryEscape(idOrAll), nil)
	if err == nil {
		if resp, derr := rt.client().Do(req); derr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var out struct {
					Cancelled int `json:"cancelled"`
				}
				if json.NewDecoder(resp.Body).Decode(&out) == nil {
					return out.Cancelled
				}
			}
		}
	}
	if rt.Fallback != nil {
		return rt.Fallback.Cancel(idOrAll)
	}
	return 0
}

func (rt *RemoteTimers) newReq(method, path string, body io.Reader) (*http.Request, error) {
	base := strings.TrimRight(strings.TrimSpace(rt.BaseURL), "/")
	if base == "" {
		return nil, errors.New("empty BaseURL")
	}
	req, err := http.NewRequest(method, base+path, body)
	if err != nil {
		return nil, err
	}
	if rt.Token != "" {
		req.Header.Set("Authorization", "Bearer "+rt.Token)
	}
	return req, nil
}
