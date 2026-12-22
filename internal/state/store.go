// Package state provides an OS-agnostic, zero-CGO, crash-safe durable state
// store for Axon nodes (atomic JSON snapshots + bounded JSONL event timeline).
// It keeps zero upward dependencies so Windows, macOS, and Linux compile into
// single static binaries with CGO_ENABLED=0.
package state

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Snapshot is the durable state envelope persisted atomically to state.json.
type Snapshot struct {
	Seq           uint64          `json:"seq"`
	FocusedCardID string          `json:"focused_card_id,omitempty"`
	Agents        json.RawMessage `json:"agents,omitempty"`
	Cards         json.RawMessage `json:"cards,omitempty"`
	Cycles        json.RawMessage `json:"cycles,omitempty"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// Store persists node state snapshots and a bounded rolling event log on disk.
type Store struct {
	mu        sync.Mutex
	dir       string
	statePath string
	eventPath string
	maxEvents int
	events    []json.RawMessage
}

// Open opens or initializes a durable Store inside dir.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{
		dir:       dir,
		statePath: filepath.Join(dir, "state.json"),
		eventPath: filepath.Join(dir, "events.jsonl"),
		maxEvents: 800,
	}
	s.loadEvents()
	return s, nil
}

// LoadSnapshot reads the latest committed Snapshot (or returns an empty one if
// none exists yet).
func (s *Store) LoadSnapshot() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var snap Snapshot
	b, err := atomicfile.Read(s.statePath)
	if os.IsNotExist(err) {
		return snap, nil
	}
	if err != nil {
		return snap, err
	}
	if err = json.Unmarshal(b, &snap); err == nil {
		return snap, nil
	}
	// A damaged file must not stop every later life from remembering. It is
	// set aside, not deleted: someone may still want to look inside.
	aside := s.statePath + ".damaged"
	if err := atomicfile.Replace(s.statePath, aside); err != nil {
		return Snapshot{}, err
	}
	fmt.Fprintf(os.Stderr, "axon env: the saved work could not be read, so this starts fresh; the old file is %s\n", aside)
	return Snapshot{}, nil
}

// SaveSnapshot atomically writes snap to state.json via temp-file + rename.
func (s *Store) SaveSnapshot(snap Snapshot) error {
	if snap.UpdatedAt.IsZero() {
		snap.UpdatedAt = time.Now()
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return atomicfile.Write(s.statePath, b, 0o600)
}

// AppendEvent appends one JSON-serializable event to the rolling event log,
// compacting events.jsonl automatically when it exceeds 2x maxEvents.
func (s *Store) AppendEvent(ev any) error {
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, json.RawMessage(raw))
	if len(s.events) > s.maxEvents*2 {
		s.events = append([]json.RawMessage(nil), s.events[len(s.events)-s.maxEvents:]...)
		return s.rewriteEventsLocked()
	}
	f, err := os.OpenFile(s.eventPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(raw, '\n'))
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

// RecentEvents returns up to limit recent raw JSON events (oldest first).
func (s *Store) RecentEvents(limit int) []json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.events)
	if limit <= 0 || limit > n {
		limit = n
	}
	return append([]json.RawMessage(nil), s.events[n-limit:]...)
}

func (s *Store) loadEvents() {
	f, err := os.Open(s.eventPath)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" {
			s.events = append(s.events, json.RawMessage(line))
		}
	}
	if len(s.events) > s.maxEvents {
		s.events = append([]json.RawMessage(nil), s.events[len(s.events)-s.maxEvents:]...)
	}
}

func (s *Store) rewriteEventsLocked() error {
	var buf []byte
	for _, e := range s.events {
		buf = append(buf, e...)
		buf = append(buf, '\n')
	}
	return atomicfile.Write(s.eventPath, buf, 0o600)
}
