package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// saidFile keeps what the user is saying to the voice on disk until it is
// answered. What a voice that ended leaves there goes to the daemon, which
// answers it wherever the user is. One without a folder only remembers.
type saidFile struct {
	dir string

	mu    sync.Mutex
	file  string
	words []heldWord
}

// hold replaces what is being answered. Nothing means it is settled.
func (s *saidFile) hold(words ...heldWord) {
	s.change(func([]heldWord) []heldWord { return words })
}

func (s *saidFile) change(to func([]heldWord) []heldWord) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.words = to(slices.Clone(s.words))
	if len(s.words) == 0 {
		if s.file != "" {
			_ = os.Remove(s.file)
			s.file = ""
		}
		return
	}
	if s.dir == "" {
		return
	}
	if s.file == "" {
		s.file = filepath.Join(s.dir, time.Now().Format("20060102-150405.000000")+".json")
	}
	s.save()
}

// all is what is being answered, oldest first.
func (s *saidFile) all() []heldWord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.words)
}

// add puts one more thing the user said after what is being answered.
func (s *saidFile) add(w heldWord) { s.change(func(l []heldWord) []heldWord { return append(l, w) }) }

// swap puts words in the place of the last thing they said.
func (s *saidFile) swap(words ...heldWord) {
	s.change(func(l []heldWord) []heldWord { return append(l[:max(0, len(l)-1)], words...) })
}

// settle ends what they said up to and with last: done, or partly done.
func (s *saidFile) settle(last heldWord, done bool) {
	s.change(func(l []heldWord) []heldWord {
		n := 1 + slices.IndexFunc(l, func(w heldWord) bool { return w.Text == last.Text && w.At.Equal(last.At) })
		if done {
			return l[n:]
		}
		for i := range l[:n] {
			l[i].Begun = true
		}
		return l
	})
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

// handOver gives those to the daemon, however long that takes to be there. Each
// goes with its name, so that one that is sent twice, because the answer got
// lost or the power went before the file did, is done once.
func handOver(ctx context.Context, files []string) {
	for wait := askAgain; len(files) > 0; {
		words, err := atomicfile.Load[[]heldWord](files[0])
		if err != nil { // it stays for the next voice
			files = files[1:]
			continue
		}
		if len(*words) > 0 {
			_, err = heldThere(ctx, http.MethodPost, "?from="+url.QueryEscape(filepath.Base(files[0])), *words)
		}
		if err == nil {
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
