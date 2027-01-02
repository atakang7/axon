// Package walls is what an agent may touch on its machine, written so that it
// can be told to a program that works for the agent outside its sandbox.
package walls

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Why a path is refused.
var (
	ErrOutside  = errors.New("sandbox: path is outside the allowed room")
	ErrReadOnly = errors.New("sandbox: folder is read-only")
	ErrLocked   = errors.New("sandbox: only the user changes this file")
)

// Folder is one folder that is open.
type Folder struct {
	Path  string `json:"path"`
	Write bool   `json:"write,omitempty"`
}

// Walls are the folders open to an agent and, in them, what only the user
// changes. All paths are real ones. A nil *Walls is no walls at all.
type Walls struct {
	Folders []Folder `json:"folders"`
	Locked  []string `json:"locked,omitempty"`
}

// Allow reports why path may not be read, or written.
func (w *Walls) Allow(path string, write bool) error {
	if w == nil {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrOutside, path)
	}
	abs = Real(filepath.Clean(abs))
	if write {
		for _, l := range w.Locked {
			if Within(abs, l) && !w.opened(abs, l) {
				return fmt.Errorf("%w: %s", ErrLocked, path)
			}
		}
	}
	var matchedRead bool
	for _, f := range w.Folders {
		if Within(abs, f.Path) {
			if !write || f.Write {
				return nil
			}
			matchedRead = true
		}
	}
	if matchedRead {
		return fmt.Errorf("%w: %s", ErrReadOnly, path)
	}
	return fmt.Errorf("%w: %s", ErrOutside, path)
}

// opened says whether a writable folder of its own inside locked holds path.
func (w *Walls) opened(path, locked string) bool {
	for _, f := range w.Folders {
		if f.Write && Within(path, f.Path) && Within(f.Path, locked) {
			return true
		}
	}
	return false
}

// Real is p without symlinks, also when its last parts do not exist yet.
func Real(p string) string {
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

// Within says whether target is root or lies inside it.
func Within(target, root string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
