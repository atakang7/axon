// Package files keeps Axon's sessions as files on this machine, one per
// working folder. An agent asks for it with storage.sessions.use: file.
package files

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/plug/internal/atomicfile"
	axon "github.com/atakang7/axon/v2/runtime"
)

func init() {
	axon.RegisterSessions("file", func(o axon.SessionOpen) (axon.SessionStore, string, error) {
		return New(o.Settings), Path(o.Settings), nil
	})
}

// Dir is the folder sessions are kept in.
func Dir(s axon.Settings) string { return filepath.Join(axon.DataDir(s), "sessions") }

// Path is the session file of the current working folder: the one pinned by
// AXON_SESSION_PATH or session.path, or the folder's own, which lets one agent
// hold a separate conversation per project.
func Path(s axon.Settings) string {
	if path := axon.String("AXON_SESSION_PATH"); path != "" {
		return path
	}
	if s.Session.Path != "" {
		return s.Session.Path
	}
	return filepath.Join(Dir(s), folderKey("")+".json")
}

// NewPath is a file of its own for a new session in folder: one folder may
// have many.
func NewPath(s axon.Settings, folder string) string {
	return filepath.Join(Dir(s), folderKey(folder)+"-"+rand.Text()[:10]+".json")
}

// folderKey names a folder, "" for the working one: its own name makes the file recognisable
// by eye, the hash keeps two folders of one name apart.
func folderKey(wd string) string {
	if wd == "" {
		wd, _ = os.Getwd()
	}
	if wd == "" {
		return "default"
	}
	if abs, err := filepath.Abs(wd); err == nil {
		wd = abs
	}
	sum := sha256.Sum256([]byte(wd))
	return filepath.Base(wd) + "-" + hex.EncodeToString(sum[:6])
}

// Store is an axon.SessionStore whose names are file paths.
type Store struct {
	dir string

	mu   sync.Mutex
	seen map[string]header
}

// header is what a file said about its session when it was last read.
type header struct {
	mod  time.Time
	size int64
	meta axon.SessionMeta
	ok   bool
}

func New(s axon.Settings) *Store { return At(Dir(s)) }

// At keeps sessions in dir.
func At(dir string) *Store { return &Store{dir: dir, seen: map[string]header{}} }

func (s *Store) Load(path string) ([]byte, error) { return atomicfile.Read(path) }

// Save replaces the file in one step, so a crash never leaves half of one.
// Sessions hold conversations: they are private to the user.
func (s *Store) Save(path string, session []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(path, session, 0o600)
}

func (s *Store) SetAside(path, label string) (string, error) {
	kept := strings.TrimSuffix(path, ".json") + "-" + label + ".json"
	if err := os.Rename(path, kept); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return kept, nil
}

// List skips a file it cannot read: one broken session does not hide the rest.
func (s *Store) List() ([]axon.SessionMeta, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var metas []axon.SessionMeta
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		if m, ok := s.meta(filepath.Join(s.dir, e.Name()), info); ok {
			metas = append(metas, m)
		}
	}
	sort.Slice(metas, func(i, j int) bool {
		if !metas[i].StartedAt.Equal(metas[j].StartedAt) {
			return metas[i].StartedAt.After(metas[j].StartedAt)
		}
		return metas[i].Path < metas[j].Path
	})
	return metas, nil
}

// meta parses a file only when it changed: an editor lists after every reply.
func (s *Store) meta(path string, info fs.FileInfo) (axon.SessionMeta, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, hit := s.seen[path]; hit && h.mod.Equal(info.ModTime()) && h.size == info.Size() {
		return h.meta, h.ok
	}
	h := header{mod: info.ModTime(), size: info.Size()}
	data, err := os.ReadFile(path)
	if err != nil {
		return h.meta, false
	}
	h.ok = json.Unmarshal(data, &h.meta) == nil
	h.meta.Path, h.meta.UpdatedAt = path, info.ModTime()
	s.seen[path] = h
	return h.meta, h.ok
}

// Meta describes the session kept at path.
func Meta(path string) (m axon.SessionMeta, ok bool) {
	data, err := os.ReadFile(path)
	return m, err == nil && json.Unmarshal(data, &m) == nil
}
