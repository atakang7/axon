// Package state keeps what the daemon knows through a restart or a crash.
package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/daemon/internal/atomicfile"
)

// Snapshot is the durable state envelope persisted atomically to state.json.
type Snapshot struct {
	Seq       uint64          `json:"seq"`
	Agents    json.RawMessage `json:"agents,omitempty"`
	Cards     json.RawMessage `json:"cards,omitempty"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// Store keeps the newest Snapshot on disk.
type Store struct {
	mu        sync.Mutex
	statePath string
}

// Open opens or initializes a durable Store inside dir.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{statePath: filepath.Join(dir, "state.json")}, nil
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
	err = json.Unmarshal(b, &snap)
	return snap, err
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
