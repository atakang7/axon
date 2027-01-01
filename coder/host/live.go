package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/internal/records"
	"github.com/atakang7/axon/v2/plug/files"
	axon "github.com/atakang7/axon/v2/runtime"
)

// Live presence: each running axon holds a lock beside its session file, so
// a second axon cannot open the same session, and posts a heartbeat to the
// records sink under live/<app>/<host>/<session>.json, which `axon who` reads.

const (
	lockBeat      = 30 * time.Second // lock file touched this often
	lockStale     = 3 * lockBeat     // an untouched lock older than this is free
	presenceFirst = 15 * time.Second // first heartbeat waits this long
	presenceBeat  = time.Minute      // heartbeat pushed to the sink this often
	presenceIdle  = 3 * presenceBeat // a heartbeat older than this is inactive
)

// ErrSessionInUse means another live axon holds the session.
var ErrSessionInUse = errors.New("session is in use by another axon")

type liveEntry struct {
	App     string    `json:"app"`
	Host    string    `json:"host"`
	PID     int       `json:"pid"`
	Session string    `json:"session"`
	Cwd     string    `json:"cwd"`
	Topic   string    `json:"topic"`
	Started time.Time `json:"started"`
	Beat    time.Time `json:"beat"`
	Ended   bool      `json:"ended,omitempty"`
}

// lockOwner is what a lock file holds.
func lockOwner() string {
	host, _ := os.Hostname()
	return fmt.Sprintf("%s:%d", host, os.Getpid())
}

// LiveOwner is the process on this machine that holds the session, 0 when none
// does.
func LiveOwner(sessionPath string) int {
	lock := sessionPath + ".lock"
	st, err := os.Stat(lock)
	if err != nil || time.Since(st.ModTime()) >= lockStale {
		return 0
	}
	b, _ := os.ReadFile(lock)
	host, _ := os.Hostname()
	h, p, _ := strings.Cut(strings.TrimSpace(string(b)), ":")
	pid, err := strconv.Atoi(p)
	if h != host || err != nil || !proctree.PIDAlive(pid) {
		return 0
	}
	return pid
}

// deadOwner reports whether a lock's owner ("host:pid") is a process on this
// host that is no longer running: an axon killed or crashed without releasing
// its lock, whose session is free now rather than after lockStale.
func deadOwner(owner string) bool {
	host, _ := os.Hostname()
	h, p, ok := strings.Cut(owner, ":")
	if !ok || h != host {
		return false
	}
	pid, err := strconv.Atoi(p)
	return err == nil && !proctree.PIDAlive(pid)
}

// lockSession claims sessionPath for this process. A lock held by another
// process and touched within lockStale is refused.
func lockSession(sessionPath string) (release func(), err error) {
	if sessionPath == "" {
		return func() {}, nil
	}
	lock := sessionPath + ".lock"
	me := lockOwner()
	if st, err := os.Stat(lock); err == nil && time.Since(st.ModTime()) < lockStale {
		if b, _ := os.ReadFile(lock); strings.TrimSpace(string(b)) != me && !deadOwner(strings.TrimSpace(string(b))) {
			return nil, fmt.Errorf("%w (%s, %s): close it or wait %s", ErrSessionInUse,
				strings.TrimSpace(string(b)), sessionPath, lockStale)
		}
	}
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(lock, []byte(me), 0o644); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(lockBeat)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case now := <-t.C:
				_ = os.Chtimes(lock, now, now)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			if b, _ := os.ReadFile(lock); strings.TrimSpace(string(b)) == me {
				_ = os.Remove(lock)
			}
		})
	}, nil
}

// GoLive locks the session and starts its heartbeat. Stop given a map leaves
// the ended entry in it, for the caller's final write, instead of pushing it.
// The returned stop
// releases the lock and marks the heartbeat ended.
func GoLive(settings axon.Settings, sessionPath string) (stop func(final map[string][]byte), err error) {
	return Launch{Settings: settings}.GoLive(sessionPath)
}

// GoLive is GoLive for a session working in the launch's folder.
func (l Launch) GoLive(sessionPath string) (stop func(final map[string][]byte), err error) {
	settings, cwd := l.Settings, l.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	release, err := lockSession(sessionPath)
	if err != nil {
		return nil, err
	}
	sink := RunSink(settings)
	if sink == nil || sessionPath == "" {
		return func(map[string][]byte) { release() }, nil
	}
	host, _ := os.Hostname()
	e := liveEntry{
		App: axon.AppName(), Host: host, PID: os.Getpid(),
		Session: filepath.Base(sessionPath), Cwd: cwd, Started: time.Now(),
	}
	name := fmt.Sprintf("live/%s/%s/%s", e.App, e.Host, e.Session)
	var mu sync.Mutex
	post := func(ended bool, final map[string][]byte) {
		mu.Lock()
		defer mu.Unlock()
		e.Beat, e.Ended, e.Topic = time.Now(), ended, sessionTopic(sessionPath, cwd)
		data, _ := json.MarshalIndent(e, "", "  ")
		if final != nil {
			final[name] = data
			return
		}
		_ = sink.Put(context.Background(), name, data)
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		// A run over in seconds never announces itself: its final write says
		// all there is, and an early push would only delay its exit.
		select {
		case <-done:
			return
		case <-time.After(presenceFirst):
		}
		post(false, nil)
		t := time.NewTicker(presenceBeat)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				post(false, nil)
			}
		}
	}()
	var once sync.Once
	return func(final map[string][]byte) {
		once.Do(func() {
			close(done)
			<-finished
			post(true, final)
			release()
		})
	}, nil
}

// sessionTopic is the session's title, or the working folder's name.
func sessionTopic(sessionPath, cwd string) string {
	if s, ok := files.Meta(sessionPath); ok && s.Title != "" {
		return s.Title
	}
	return filepath.Base(cwd)
}

// RunWho prints the current state of every Axon agent across machines using
// the daemon's /v1/state endpoint (one query, <1s). If no local daemon is
// reachable and ClickHouse is configured, it runs the same single query directly.
func RunWho(settings axon.Settings) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rows, err := fetchStateNow(ctx, settings)
	if err != nil {
		return err
	}
	sort.Slice(rows, func(i, j int) bool {
		ai, aj := state.IsActive(rows[i].State), state.IsActive(rows[j].State)
		if ai != aj {
			return ai
		}
		if rows[i].State == state.NeedsYou && rows[j].State != state.NeedsYou {
			return true
		}
		if rows[j].State == state.NeedsYou && rows[i].State != state.NeedsYou {
			return false
		}
		return rows[i].At.After(rows[j].At)
	})

	active := 0
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "STATE\tAPP\tMACHINE\tAGENT\tSTEP\tUPDATED")
	for _, r := range rows {
		if state.IsActive(r.State) {
			active++
		}
		detail := r.Step
		if r.State == state.NeedsYou && r.Question != "" {
			detail = r.Question
		} else if (r.State == state.Failed || r.State == state.Unknown) && r.Reason != "" {
			detail = r.Reason
		}
		if detail == "" {
			detail = "-"
		}
		name := r.AgentName
		if name == "" {
			name = r.AgentID
		}
		ago := "-"
		if !r.At.IsZero() {
			ago = time.Since(r.At).Round(time.Second).String() + " ago"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", r.State, r.App, r.Machine, name, detail, ago)
	}
	w.Flush()
	fmt.Printf("%d active\n", active)
	return nil
}

func fetchStateNow(ctx context.Context, settings axon.Settings) ([]state.Row, error) {
	// 1. Primary: query local daemon's /v1/state endpoint (windows never hold DB credentials).
	addr := client.LocalAddr()
	if addr != "" {
		httpClient := client.As(node.App, "who").Client(2 * time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, trust.URL(addr)+"/v1/state", nil)
		if err == nil {
			if resp, err := httpClient.Do(req); err == nil {
				defer resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					var out struct {
						Agents []state.Row `json:"agents"`
					}
					if json.NewDecoder(resp.Body).Decode(&out) == nil {
						return out.Agents, nil
					}
				}
			}
		}
	}
	// 2. Fallback: direct single StateNow query when ClickHouse is configured and no daemon is running.
	if db, ok := records.FindClickHouse(settings.Records.NewSink()); ok {
		return state.ClickHouseStore{DB: db}.StateNow(ctx, time.Now().UTC(), state.DaemonStaleAfter)
	}
	return nil, errors.New("no local daemon or ClickHouse state store reachable")
}
