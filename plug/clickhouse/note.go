package clickhouse

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/plug/internal/atomicfile"
)

// note is what this machine knows of a session file's copy in the database. It
// lives in .sync beside the file and carries the time of the file it speaks of:
// a file with another time has been saved since, and is owed.
type note struct {
	Name  string `json:"name"`            // the session's name in the database
	Stamp int64  `json:"stamp,omitempty"` // when the copy it was the same as got there, in ms
	Sum   string `json:"sum,omitempty"`   // of the file, back then
	// Trying is the sum of a copy being sent: a process that ends before the
	// answer still knows its own copy again.
	Trying string `json:"trying,omitempty"`
	// Apart is set when two machines had gone on with the session, until the
	// user has been told.
	Apart bool `json:"apart,omitempty"`
}

func notePath(path string) string {
	return filepath.Join(filepath.Dir(path), ".sync", filepath.Base(path))
}

func baseName(path string) string { return strings.TrimSuffix(filepath.Base(path), ".json") }

func readNote(path string) (n note, ok bool) {
	data, err := atomicfile.Read(notePath(path))
	return n, err == nil && json.Unmarshal(data, &n) == nil && n.Name != ""
}

// writeNote notes n for the file as it was at time of; the zero time leaves the
// file owed.
func writeNote(path string, n note, of time.Time) {
	if of.IsZero() {
		of = time.Unix(1, 0)
	}
	data, err := json.Marshal(n)
	if err != nil || os.MkdirAll(filepath.Dir(notePath(path)), 0o755) != nil {
		return
	}
	if atomicfile.Write(notePath(path), data, 0o600) == nil {
		_ = os.Chtimes(notePath(path), of, of)
	}
}

// firstNote begins the note of a file about to be saved, so that it is known to
// be owed whatever happens next.
func firstNote(path string) { writeNote(path, note{Name: baseName(path)}, time.Time{}) }

// owed lists the files in dir saved since their last copy.
func owed(dir string) (paths []string) {
	notes, _ := os.ReadDir(filepath.Join(dir, ".sync"))
	for _, e := range notes {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		file, err := os.Stat(path)
		if err != nil {
			continue
		}
		if info, err := e.Info(); err == nil && !info.ModTime().Equal(file.ModTime()) {
			paths = append(paths, path)
		}
	}
	return paths
}

func sumOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// head is the part of a session that says which one it is.
type head struct {
	ID   string `json:"id"`
	Turn int    `json:"turn"`
}

func headOf(data []byte) (h head, ok bool) { return h, json.Unmarshal(data, &h) == nil }
