package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// saidFile keeps what the user is saying to the voice on disk until it is
// answered. What a voice that ended leaves there goes to the daemon, which
// answers it wherever the user is. A nil one keeps nothing.
type saidFile struct {
	dir string

	mu    sync.Mutex
	file  string
	words []heldWord
}

// hold replaces what is being answered. Nothing means it is settled.
func (s *saidFile) hold(words ...heldWord) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.words = words
	if len(words) == 0 {
		if s.file != "" {
			_ = os.Remove(s.file)
			s.file = ""
		}
		return
	}
	if s.file == "" {
		s.file = filepath.Join(s.dir, time.Now().Format("20060102-150405.000000")+".json")
	}
	s.save()
}

// begin is called before the first thing is done about it, so that it is not
// done again from the start.
func (s *saidFile) begin() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == "" {
		return
	}
	for i := range s.words {
		s.words[i].Begun = true
	}
	s.save()
}

func (s *saidFile) save() {
	if b, err := json.Marshal(s.words); err == nil {
		_ = os.MkdirAll(s.dir, 0o700)
		_ = atomicfile.Save(s.file, b)
	}
}

// left lists what a voice before this one never settled.
func (s *saidFile) left() []string {
	files, _ := filepath.Glob(filepath.Join(s.dir, "*.json"))
	return files
}

// handOver gives those to the daemon, however long that takes to be there.
func handOver(ctx context.Context, files []string) {
	for wait := askAgain; len(files) > 0; {
		var words []heldWord
		b, err := os.ReadFile(files[0])
		if err != nil || json.Unmarshal(b, &words) != nil || len(words) == 0 {
			_ = os.Remove(files[0])
			files = files[1:]
			continue
		}
		if _, err := heldThere(ctx, http.MethodPost, words); err == nil {
			_ = os.Remove(files[0])
			files = files[1:]
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
			wait = min(2*wait, askAgainMost)
		}
	}
}
