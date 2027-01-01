// Package tracefile is the trace files of this machine: where they are, how
// spans get into one, and how the maps and statistics read them back.
package tracefile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/proctree"
	axon "github.com/atakang7/axon/v2/runtime"
)

// Dir is the folder of this machine's trace files.
func Dir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("trace folder: %w", err)
	}
	return filepath.Join(base, "axon", "trace"), nil
}

// File takes the spans of one agent, one JSON line each.
type File struct {
	path string
	tell func(string)

	mu   sync.Mutex
	f    *os.File
	said bool
}

// Create starts a new trace file. tell is told once if writing fails.
func Create(tell func(string)) (*File, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create trace folder: %w", err)
	}
	name := filepath.Join(dir, fmt.Sprintf("%s-%d", time.Now().Format("20060102-150405"), os.Getpid()))
	path := name + ".jsonl"
	for n := 2; ; n++ { // a process may run several agents
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			return &File{path: path, tell: tell, f: f}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("open trace file: %w", err)
		}
		path = fmt.Sprintf("%s-%d.jsonl", name, n)
	}
}

// Live reports whether the process that made path still runs here.
func Live(path string) bool {
	f := strings.Split(strings.TrimSuffix(filepath.Base(path), ".jsonl"), "-")
	if len(f) < 3 {
		return false
	}
	pid, err := strconv.Atoi(f[2])
	return err == nil && proctree.PIDAlive(pid)
}

func (t *File) String() string { return t.path }

// Write adds s; after Close it does nothing, since work that outlives the
// agent's last turn may still finish.
func (t *File) Write(s axon.Span) {
	line, err := json.Marshal(s)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f == nil {
		return
	}
	if err == nil {
		_, err = t.f.Write(append(line, '\n'))
	}
	if err != nil && !t.said {
		t.said = true
		t.tell("traces are not being written: " + err.Error())
	}
}

func (t *File) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f == nil {
		return nil
	}
	err := t.f.Close()
	t.f = nil
	return err
}

// Spans reports whether path holds spans; files from before them hold events.
func Spans(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	n, _ := io.ReadFull(f, head)
	return isSpan(head[:n])
}

func isSpan(line []byte) bool { return bytes.HasPrefix(line, []byte(`{"trace_id":`)) }

// Clean removes the files of Dir last written before then that old says may go.
func Clean(before time.Time, old func(path string) bool) {
	dir, err := Dir()
	if err != nil {
		return
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	for _, path := range files {
		if info, err := os.Stat(path); err == nil && info.ModTime().Before(before) && old(path) {
			_ = os.Remove(path)
		}
	}
}
