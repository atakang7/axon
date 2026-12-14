package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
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

func TestSessionSyncerPutsEachTurnAndSkipsOvertakenOnes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.json")
	sink := &slowSink{entered: make(chan struct{}), release: make(chan struct{})}
	s := &sessionSyncer{sink: sink}
	turn := func(text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		s.turnDone(path)
	}
	turn("one")
	<-sink.entered
	turn("two")
	turn("three")
	close(sink.release)
	s.wg.Wait()

	if len(sink.got) != 2 || !strings.HasSuffix(sink.got[0], "/chat.json=one") || !strings.HasSuffix(sink.got[1], "/chat.json=three") {
		t.Fatalf("puts = %q, want turn one then turn three", sink.got)
	}
}

func TestSessionSyncerWithoutSinkDoesNothing(t *testing.T) {
	s := &sessionSyncer{}
	s.turnDone("missing.json")
	s.wg.Wait()
}
