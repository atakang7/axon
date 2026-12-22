package proctree

import (
	"encoding/json"
	"os"
	"sync"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// List is the programs running now, kept in a file, so that a later life of
// this one can end those it did not get to end.
type List struct {
	file string
	mu   sync.Mutex
	runs map[int]string // by number, when each was born
}

// Reopen ends what the last life left running, and starts a new list.
func Reopen(file string) *List {
	left := map[int]string{}
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &left)
	}
	var all sync.WaitGroup
	for pid, when := range left {
		if pid > 1 && when != "" && born(pid) == when {
			all.Go(func() { end(pid) })
		}
	}
	all.Wait()
	l := &List{file: file, runs: map[int]string{}}
	l.save()
	return l
}

// Add keeps a program Command started, until the returned func is called.
func (l *List) Add(pid int) func() {
	when := born(pid)
	if l == nil || when == "" {
		return func() {}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.runs[pid] = when
	l.save()
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.runs, pid)
		l.save()
	}
}

func (l *List) save() {
	if b, err := json.Marshal(l.runs); err == nil {
		_ = atomicfile.Write(l.file, b, 0o600)
	}
}
