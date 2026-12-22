// Package state provides an OS-agnostic, zero-CGO, crash-safe durable state
// store for Axon nodes (atomic JSON snapshots).
// It keeps zero upward dependencies so Windows, macOS, and Linux compile into
// single static binaries with CGO_ENABLED=0.
package state

import (
	"encoding/json"
	"os"
	"path/filepath"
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

// Store persists node state snapshots on disk.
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
