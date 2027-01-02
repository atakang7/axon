package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/proctree"
	axon "github.com/atakang7/axon/v2/runtime"
)

// Live presence: each running axon holds a lock beside its session file, so
// a second axon cannot open the same session. Live agent state flows through
// the daemon's /v1/state pipeline (replacing the old live/<app>/<host>/<session>
// file heartbeat).

const (
	lockBeat  = 30 * time.Second // lock file touched this often
	lockStale = 3 * lockBeat     // an untouched lock older than this is free
)

// ErrSessionInUse means another live axon holds the session.
var ErrSessionInUse = errors.New("session is in use by another axon")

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

// GoLive locks the session for this process. The returned stop releases the
// session lock.
func GoLive(settings axon.Settings, sessionPath string) (stop func(final map[string][]byte), err error) {
	return Launch{Settings: settings}.GoLive(sessionPath)
}

// GoLive locks sessionPath for this launch.
func (l Launch) GoLive(sessionPath string) (stop func(final map[string][]byte), err error) {
	release, err := lockSession(sessionPath)
	if err != nil {
		return nil, err
	}
	return func(map[string][]byte) { release() }, nil
}
