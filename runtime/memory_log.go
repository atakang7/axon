package axon

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// MemoryLog is where memories are kept. It only keeps them: what is worth
// remembering and what bears on a question is the MemoryStore's work.
type MemoryLog interface {
	// Load returns every record as it was last written, oldest first.
	Load(ctx context.Context) ([]MemoryRecord, error)
	// Write keeps records; one with a known ID replaces the older one.
	Write(ctx context.Context, recs ...MemoryRecord) error
	// String names the place for a person.
	String() string
}

// MemoryAway is the error of a log that can't be reached for now. The agent
// goes on without memory and asks again later.
type MemoryAway struct{ Err error }

func (e MemoryAway) Error() string { return "memory can't be reached: " + e.Err.Error() }
func (e MemoryAway) Unwrap() error { return e.Err }

// MemoryOpen is what a memory plug gets to open its log.
type MemoryOpen struct {
	Settings Settings
	// Tell shows the user one line; it is never nil.
	Tell func(text string)
}

// OpenMemoryLog opens a memory plug's log.
type OpenMemoryLog func(MemoryOpen) (MemoryLog, error)

const defaultMemoryPlug = "file"

// memoryRetry is how long an away memory is left alone.
const memoryRetry = time.Minute

var (
	memoryPlugsMu sync.RWMutex
	memoryPlugs   = map[string]OpenMemoryLog{}
)

// RegisterMemory makes a log available as storage.memory: <use>.
func RegisterMemory(use string, open OpenMemoryLog) {
	memoryPlugsMu.Lock()
	defer memoryPlugsMu.Unlock()
	memoryPlugs[use] = open
}

func memoryPlug(use string) (OpenMemoryLog, bool) {
	memoryPlugsMu.RLock()
	defer memoryPlugsMu.RUnlock()
	open, ok := memoryPlugs[cmp.Or(use, defaultMemoryPlug)]
	return open, ok
}

// memoryPlugNames lists every accepted storage.memory, for messages.
func memoryPlugNames() string {
	memoryPlugsMu.RLock()
	defer memoryPlugsMu.RUnlock()
	var names []string
	for use := range memoryPlugs {
		names = append(names, use)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// OpenMemoryPlug opens the memory the settings name.
func OpenMemoryPlug(settings Settings, embed TextEmbedder, tell func(string)) (*MemoryStore, error) {
	open, ok := memoryPlug(settings.Memory.Use)
	if !ok {
		return nil, fmt.Errorf("unknown memory plug %q (expected one of: %s)", cmp.Or(settings.Memory.Use, defaultMemoryPlug), memoryPlugNames())
	}
	if tell == nil {
		tell = func(string) {}
	}
	log, err := open(MemoryOpen{Settings: settings, Tell: tell})
	if err != nil {
		return nil, err
	}
	return OpenMemory(log, embed)
}
