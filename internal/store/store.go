// Package store defines the persistence and telemetry sink primitives for
// Axon: Sink, BatchSink, FSSink, MemorySink, FallbackSink, PrefixSink, and
// NoopSink — all instance-scoped with zero global state.
package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/atakang7/axon/v2/internal/node"
)

// ErrNotFound is returned by Sink.Get when a record does not exist.
var ErrNotFound = errors.New("store: record not found")

// Sink is an append/key-value record backend (local disk, Git, ClickHouse, or
// in-memory fake).
type Sink interface {
	Put(ctx context.Context, name string, data []byte) error
	List(ctx context.Context, prefix string) ([]string, error)
	Get(ctx context.Context, name string) ([]byte, error)
}

// BatchSink is an optional interface for Sinks that can write multiple records
// in one atomic batch or request.
type BatchSink interface {
	PutAll(ctx context.Context, files map[string][]byte) error
}

// PutAll writes files to s, using BatchSink when supported.
func PutAll(ctx context.Context, s Sink, files map[string][]byte) error {
	if s == nil || len(files) == 0 {
		return nil
	}
	if b, ok := s.(BatchSink); ok {
		return b.PutAll(ctx, files)
	}
	for name, data := range files {
		if err := s.Put(ctx, name, data); err != nil {
			return err
		}
	}
	return nil
}

// FSSink stores records as files under Root, rejecting any key that escapes Root.
type FSSink struct {
	Root string
}

func (f FSSink) resolve(name string) (string, error) {
	clean := strings.TrimLeft(filepath.ToSlash(name), "/")
	return node.ConfinePath(f.Root, filepath.FromSlash(clean))
}

func (f FSSink) Put(_ context.Context, name string, data []byte) error {
	p, err := f.resolve(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

func (f FSSink) Get(_ context.Context, name string) ([]byte, error) {
	p, err := f.resolve(name)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return b, err
}

func (f FSSink) List(_ context.Context, prefix string) ([]string, error) {
	prefix = strings.TrimLeft(filepath.ToSlash(prefix), "/")
	var out []string
	err := filepath.WalkDir(f.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(f.Root, path)
		if err != nil {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if prefix == "" || strings.HasPrefix(slash, prefix) {
			out = append(out, slash)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// MemorySink is a concurrency-safe in-memory Sink for offline tests.
type MemorySink struct {
	mu    sync.RWMutex
	files map[string][]byte
}

func NewMemorySink() *MemorySink {
	return &MemorySink{files: map[string][]byte{}}
}

func (m *MemorySink) Put(_ context.Context, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files == nil {
		m.files = map[string][]byte{}
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	m.files[strings.TrimLeft(name, "/")] = cp
	return nil
}

func (m *MemorySink) Get(_ context.Context, name string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.files[strings.TrimLeft(name, "/")]
	if !ok {
		return nil, ErrNotFound
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, nil
}

func (m *MemorySink) List(_ context.Context, prefix string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	prefix = strings.TrimLeft(prefix, "/")
	var out []string
	for k := range m.files {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, nil
}

// FallbackSink tries Remote first and falls back to Local on error.
type FallbackSink struct {
	Remote, Local Sink
}

func (f FallbackSink) Put(ctx context.Context, name string, data []byte) error {
	if err := f.Remote.Put(ctx, name, data); err != nil {
		return f.Local.Put(ctx, name, data)
	}
	return nil
}

func (f FallbackSink) PutAll(ctx context.Context, files map[string][]byte) error {
	if err := PutAll(ctx, f.Remote, files); err != nil {
		return PutAll(ctx, f.Local, files)
	}
	return nil
}

func (f FallbackSink) Get(ctx context.Context, name string) ([]byte, error) {
	if b, err := f.Remote.Get(ctx, name); err == nil {
		return b, nil
	}
	return f.Local.Get(ctx, name)
}

func (f FallbackSink) List(ctx context.Context, prefix string) ([]string, error) {
	if names, err := f.Remote.List(ctx, prefix); err == nil {
		return names, nil
	}
	return f.Local.List(ctx, prefix)
}

// PrefixSink scopes all keys under Prefix.
type PrefixSink struct {
	Prefix string
	Inner  Sink
}

func (p PrefixSink) key(name string) string {
	pref := strings.Trim(p.Prefix, "/")
	if pref == "" {
		return strings.TrimLeft(name, "/")
	}
	return pref + "/" + strings.TrimLeft(name, "/")
}

func (p PrefixSink) Put(ctx context.Context, name string, data []byte) error {
	return p.Inner.Put(ctx, p.key(name), data)
}

func (p PrefixSink) Get(ctx context.Context, name string) ([]byte, error) {
	return p.Inner.Get(ctx, p.key(name))
}

func (p PrefixSink) List(ctx context.Context, prefix string) ([]string, error) {
	names, err := p.Inner.List(ctx, p.key(prefix))
	if err != nil {
		return nil, err
	}
	strip := strings.Trim(p.Prefix, "/") + "/"
	if strip == "/" {
		return names, nil
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, strings.TrimPrefix(n, strip))
	}
	return out, nil
}

// NoopSink discards all writes and returns empty listings.
type NoopSink struct{}

func (NoopSink) Put(context.Context, string, []byte) error   { return nil }
func (NoopSink) Get(context.Context, string) ([]byte, error) { return nil, ErrNotFound }
func (NoopSink) List(context.Context, string) ([]string, error) {
	return nil, nil
}
