package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// slowSink holds its first Put until released, so later turns pile up behind it.
type slowSink struct {
	mu      sync.Mutex
	got     []string
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *slowSink) Put(_ context.Context, name string, data []byte) error {
	s.once.Do(func() { close(s.entered); <-s.release })
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, name+"="+string(data))
	return nil
}
func (s *slowSink) List(context.Context, string) ([]string, error) { return nil, nil }
func (s *slowSink) Get(context.Context, string) ([]byte, error)    { return nil, nil }

func TestSessionSyncerBatchesTurnsIntoOnePush(t *testing.T) {
	old := sessionSyncDelay
	sessionSyncDelay = time.Hour // only the flush below pushes
	defer func() { sessionSyncDelay = old }()
	path := filepath.Join(t.TempDir(), "chat.json")
	sink := &slowSink{entered: make(chan struct{}), release: make(chan struct{})}
	close(sink.release)
	s := &sessionSyncer{sink: sink}
	for _, text := range []string{"one", "two", "three"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		s.turnDone(path)
	}
	s.flush()
	if len(sink.got) != 1 || !strings.HasSuffix(sink.got[0], "/chat.json=three") {
		t.Fatalf("puts = %q, want one push of turn three", sink.got)
	}
}

func TestSessionSyncerPushesByItself(t *testing.T) {
	old := sessionSyncDelay
	sessionSyncDelay = time.Millisecond
	defer func() { sessionSyncDelay = old }()
	path := filepath.Join(t.TempDir(), "chat.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	sink := &slowSink{entered: make(chan struct{}), release: make(chan struct{})}
	close(sink.release)
	s := &sessionSyncer{sink: sink}
	s.turnDone(path)
	select {
	case <-sink.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("nothing was pushed")
	}
	s.flush() // waits for the push to end before the delay is put back
}

func TestSessionSyncerCloseFlushesPending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.json")
	sink := &slowSink{entered: make(chan struct{}), release: make(chan struct{})}
	close(sink.release)
	s := &sessionSyncer{sink: sink}
	_ = os.WriteFile(path, []byte("last"), 0o600)
	s.turnDone(path)
	if files := s.take(); len(files) != 1 {
		t.Fatalf("pending = %d files, want the pending turn handed off on close", len(files))
	}
}

func TestSessionSyncerWithoutSinkDoesNothing(t *testing.T) {
	s := &sessionSyncer{}
	s.turnDone("missing.json")
	s.close(nil)
}
