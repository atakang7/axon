// Package clickhouse keeps Axon's sessions in ClickHouse, so any machine can go
// on with any of them. An agent asks for it with storage.sessions.use:
// clickhouse; the address is the records setting.
//
// A session is worked on as a file on this machine and copied to the database
// behind the turn: the agent never waits for the network, and what could not be
// copied is copied later. Beside every such file a small note says which copy in
// the database it was last the same as, which is how two machines that went on
// with one session are noticed instead of one replacing the other.
package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/records"
	"github.com/atakang7/axon/v2/plug/files"
	axon "github.com/atakang7/axon/v2/runtime"
)

var (
	// Delay gathers what is saved within it into one copy.
	Delay = 20 * time.Second

	// Later copies what dir, or a trace file, still owes the database after
	// this process has ended, so that ending never waits for the network. Nil does it at once.
	Later func(dir string) error

	pullEvery = 2 * time.Minute
)

const (
	askWait  = time.Second // to ask for a newer copy while a session opens
	copyWait = time.Minute
)

func init() { axon.RegisterSessions("clickhouse", open) }

// database is the configured ClickHouse, if there is one.
func database(s axon.Settings) (records.ClickHouseSink, bool) {
	if testing.Testing() && s.Records == axon.DefaultSettings().Records {
		return records.ClickHouseSink{}, false // tests never touch the real one
	}
	return records.FindClickHouse(s.Records.NewSink())
}

func open(o axon.SessionOpen) (axon.SessionStore, string, error) {
	local, path := files.New(o.Settings), files.Path(o.Settings)
	db, ok := database(o.Settings)
	if !ok {
		return local, path, nil
	}
	s := &store{Store: local, copier: copier{db: db}, tell: o.Tell, open: path, dir: files.Dir(o.Settings), fresh: o.Fresh, saved: map[string]bool{}, done: make(chan struct{})}
	if !o.Fresh {
		go s.follow()
	}
	return s, path, nil
}

type store struct {
	*files.Store
	copier
	dir   string
	tell  func(string)
	fresh bool
	done  chan struct{}

	mu     sync.Mutex
	open   string
	saved  map[string]bool // since the last copy
	timer  *time.Timer
	closed bool
}

// Load looks for a newer copy from another machine first, but not for long: a
// database that is away must not keep an agent from starting.
func (s *store) Load(path string) ([]byte, error) {
	if !s.fresh {
		s.newest(path)
	}
	s.mu.Lock()
	s.open = path
	s.mu.Unlock()
	s.sayApart(path)
	return s.Store.Load(path)
}

func (s *store) Save(path string, session []byte) error {
	if _, err := os.Stat(notePath(path)); err != nil {
		firstNote(path)
	}
	if err := s.Store.Save(path, session); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved[path] = true
	s.arm()
	return nil
}

// arm copies what was saved in a moment. The caller holds mu.
func (s *store) arm() {
	if s.timer == nil && !s.closed {
		s.timer = time.AfterFunc(Delay, s.copySaved)
	}
}

func (s *store) copySaved() {
	s.mu.Lock()
	saved := s.saved
	s.saved, s.timer = map[string]bool{}, nil
	s.mu.Unlock()
	for path := range saved {
		err := s.push(path)
		if err == nil && samePath(path, s.opened()) {
			s.sayApart(path)
		}
		if err != nil {
			s.mu.Lock()
			s.saved[path] = true // the next round tries again
			s.arm()
			s.mu.Unlock()
		}
	}
}

// SetAside gives the session that leaves a name of its own in the database too.
// The new one takes over the old name there, unless what leaves is unreadable:
// then the copy in the database may be the only good one.
func (s *store) SetAside(path, label string) (string, error) {
	kept, err := s.Store.SetAside(path, label)
	if err != nil || kept == "" {
		return kept, err
	}
	if data, err := os.ReadFile(kept); err == nil && json.Valid(data) {
		writeNote(kept, note{Name: baseName(kept)}, time.Time{})
	} else {
		_ = os.Remove(notePath(path))
	}
	return kept, nil
}

// follow copies what earlier runs could not, then keeps bringing in the
// sessions of other machines.
func (s *store) follow() {
	for _, path := range owed(s.dir) {
		if held(path) && !samePath(path, s.opened()) {
			continue // the axon that has it open copies it
		}
		s.mu.Lock()
		s.saved[path] = true
		s.mu.Unlock()
	}
	s.copySaved()
	t := time.NewTicker(pullEvery)
	defer t.Stop()
	for {
		_ = s.pull(s.dir, s.opened) // away: the next round asks again
		select {
		case <-s.done:
			return
		case <-t.C:
		}
	}
}

func (s *store) opened() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open
}

// sayApart tells the user, once, that the session went two ways.
func (s *store) sayApart(path string) {
	n, _ := readNote(path)
	info, err := os.Stat(notePath(path))
	if !n.Apart || err != nil || s.tell == nil {
		return
	}
	n.Apart = false
	writeNote(path, n, info.ModTime())
	s.tell("This session was also gone on with on another machine. Both are kept: this one is now saved on its own.")
}

// Close leaves what is still to be copied to Later.
func (s *store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.done)
	if s.timer != nil {
		s.timer.Stop()
	}
	dirs := map[string]bool{filepath.Dir(s.open): true}
	for path := range s.saved {
		dirs[filepath.Dir(path)] = true
	}
	s.mu.Unlock()
	for dir := range dirs {
		if len(owed(dir)) == 0 {
			continue
		}
		if Later == nil || Later(dir) != nil {
			_ = s.copyOwed(dir)
		}
	}
	return nil
}

// Copy sends the database every session in dir that it does not have yet.
func Copy(settings axon.Settings, dir string) error {
	db, ok := database(settings)
	if !ok {
		return nil
	}
	if strings.HasSuffix(dir, ".jsonl") {
		// Also those of agents this one started, whose own sender was stopped
		// with the command they ran as.
		return errors.Join(sendTraces(db, dir), sendLeftTraces(db))
	}
	return (&copier{db: db}).copyOwed(dir)
}

func (c *copier) copyOwed(dir string) (err error) {
	for _, path := range owed(dir) {
		if e := c.push(path); e != nil {
			err = e
		}
	}
	return err
}

func timeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}
