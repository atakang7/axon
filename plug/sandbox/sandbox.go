// Package sandbox puts an agent's tools inside an OS-enforced room while the
// runtime loop and model key stay outside. It implements axon.CommandRunner.
package sandbox

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// ErrOutsideRoom is returned when a tool attempts to touch a path outside the
// room's allowed folders.
var ErrOutsideRoom = errors.New("sandbox: path is outside the allowed room")

// ErrReadOnly is returned when a tool attempts to write inside a read-only folder.
var ErrReadOnly = errors.New("sandbox: folder is read-only")

// FolderGrant is one directory mounted into the room.
type FolderGrant struct {
	Path  string
	Write bool
}

// Config configures one sandbox room.
type Config struct {
	Name     string
	Folders  []FolderGrant
	Internet bool
	Outside  bool
}

// Room is an isolated execution room implementing axon.CommandRunner.
type Room struct {
	cfg     Config
	folders []FolderGrant
	os      osRoom
}

// Open prepares the OS sandbox room and grants access only to cfg.Folders.
// If the OS sandbox cannot be prepared, Open returns an error and never falls
// back to unsandboxed execution.
func Open(cfg Config) (*Room, error) {
	if cfg.Name == "" {
		cfg.Name = "axon-room"
	}
	grants := make([]FolderGrant, 0, len(cfg.Folders))
	for _, g := range cfg.Folders {
		if strings.TrimSpace(g.Path) == "" {
			continue
		}
		abs, err := filepath.Abs(g.Path)
		if err != nil {
			return nil, fmt.Errorf("sandbox: resolve %q: %w", g.Path, err)
		}
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			abs = real
		}
		grants = append(grants, FolderGrant{Path: filepath.Clean(abs), Write: g.Write})
	}
	r := &Room{cfg: cfg, folders: grants}
	if err := r.openOS(); err != nil {
		return nil, err
	}
	return r, nil
}

// Close tears down the OS sandbox profile and releases resources.
func (r *Room) Close() error {
	if r == nil {
		return nil
	}
	return r.closeOS()
}

// InternetAllowed reports whether outbound internet access is enabled for this room.
func (r *Room) InternetAllowed() bool {
	return r != nil && r.cfg.Internet
}

// AllowPath checks whether path is inside one of the room's allowed folders
// (with write permission if write is true). File tools call this so they see
// the exact same room as the shell.
func (r *Room) AllowPath(path string, write bool) error {
	if r == nil || r.cfg.Outside {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrOutsideRoom, path)
	}
	abs = filepath.Clean(abs)
	abs = resolveRealPath(abs)
	var matchedRead bool
	for _, g := range r.folders {
		if withinDir(abs, g.Path) {
			if !write || g.Write {
				return nil
			}
			matchedRead = true
		}
	}
	if matchedRead {
		return fmt.Errorf("%w: %s", ErrReadOnly, path)
	}
	return fmt.Errorf("%w: %s", ErrOutsideRoom, path)
}

func resolveRealPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(real)
	}
	// Walk up until we find an existing ancestor so symlinks anywhere in the
	// prefix cannot be bypassed by appending nonexistent subdirectories.
	var tail []string
	cur := p
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(p)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			res := filepath.Clean(real)
			for i := len(tail) - 1; i >= 0; i-- {
				res = filepath.Join(res, tail[i])
			}
			return filepath.Clean(res)
		}
	}
}

func withinDir(target, root string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
