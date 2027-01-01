package files

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	axon "github.com/atakang7/axon/v2/runtime"
)

func init() {
	axon.RegisterMemory("file", func(o axon.MemoryOpen) (axon.MemoryLog, error) {
		return Memory(MemoryPath(o.Settings)), nil
	})
}

// MemoryPath is the memory file of this machine: memory.path, AXON_MEMORY, or
// %LOCALAPPDATA%/axon/memory.jsonl (the XDG data folder elsewhere).
func MemoryPath(s axon.Settings) string {
	if path := cmp.Or(s.Memory.Path, os.Getenv("AXON_MEMORY")); path != "" {
		return path
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "axon", "memory.jsonl")
}

// Memory is an axon.MemoryLog in the file it names. Records are only added at
// the end, so nothing written is lost; the newest line of an ID counts.
type Memory string

func (m Memory) String() string { return string(m) }

// Load skips lines it can't read; a missing file is an empty memory.
func (m Memory) Load(context.Context) ([]axon.MemoryRecord, error) {
	f, err := os.Open(string(m))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var recs []axon.MemoryRecord
	at := map[string]int{}
	lines := bufio.NewScanner(f)
	lines.Buffer(make([]byte, 1<<20), 1<<24)
	for lines.Scan() {
		var r axon.MemoryRecord
		if json.Unmarshal(lines.Bytes(), &r) != nil || r.ID == "" {
			continue
		}
		if i, ok := at[r.ID]; ok {
			recs[i] = r
			continue
		}
		at[r.ID] = len(recs)
		recs = append(recs, r)
	}
	return recs, lines.Err()
}

func (m Memory) Write(_ context.Context, recs ...axon.MemoryRecord) error {
	var lines bytes.Buffer
	enc := json.NewEncoder(&lines) // ends every record with a newline
	for _, r := range recs {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(string(m)), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(string(m), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(lines.Bytes()); err != nil {
		return err
	}
	return f.Sync()
}
