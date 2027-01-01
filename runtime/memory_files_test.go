package axon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
)

func init() {
	RegisterMemory("file", func(o MemoryOpen) (MemoryLog, error) {
		path := o.Settings.Memory.Path
		if path == "" {
			path = os.Getenv("AXON_MEMORY")
		}
		return testMemory(path), nil
	})
}

// testMemory keeps memories in a file, so a test can look at them and open them
// again. The real plug lives in plug/files, which this package's own tests
// cannot import.
type testMemory string

func (m testMemory) String() string { return string(m) }

func (m testMemory) Load(context.Context) ([]MemoryRecord, error) {
	b, err := os.ReadFile(string(m))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var recs []MemoryRecord
	for line := range bytes.Lines(b) {
		var r MemoryRecord
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, err
		}
		recs = append(recs, r)
	}
	return recs, nil
}

func (m testMemory) Write(_ context.Context, recs ...MemoryRecord) error {
	f, err := os.OpenFile(string(m), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, r := range recs {
		if err := json.NewEncoder(f).Encode(r); err != nil {
			return err
		}
	}
	return nil
}
