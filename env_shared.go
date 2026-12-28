package axon

// env_shared.go: a project in the house's shared folder is already on every
// machine, so the command travels and the files do not. Any other project is
// copied, see env_mirror.go.

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// envPlace is a folder by where it is in the shared folder: the same words
// mean the same files on every machine, whatever the path is there.
type envPlace struct {
	ID   string `json:"id"`   // which shared folder
	Path string `json:"path"` // inside it, with slashes
}

// inside is p seen from folder, false when p is not in it.
func inside(folder, p string) (string, bool) {
	try := func(folder, p string) (string, bool) {
		rel, err := filepath.Rel(folder, p)
		return filepath.ToSlash(rel), err == nil && filepath.IsLocal(rel)
	}
	folder, ferr := filepath.Abs(folder)
	p, perr := filepath.Abs(p)
	if ferr != nil || perr != nil {
		return "", false
	}
	if rel, ok := try(folder, p); ok {
		return rel, true
	}
	if f, err := filepath.EvalSymlinks(folder); err == nil {
		folder = f
	}
	if f, err := filepath.EvalSymlinks(p); err == nil {
		p = f
	}
	return try(folder, p)
}

// place is where this axon's project is in the shared folder, nil when it is
// not in it. The daemon here knows the folder.
func (e *Envs) place(ctx context.Context) *envPlace {
	if e.Local == "" {
		return nil
	}
	self, ok := e.Self(ctx)
	e.foundMu.Lock()
	defer e.foundMu.Unlock()
	if ok && self.Shared != "" {
		e.shared = self
	}
	// A daemon that is silent for a moment does not move the project.
	if e.shared.Shared == "" {
		return nil
	}
	rel, in := inside(e.shared.SharedAt, e.Local)
	if !in {
		return nil
	}
	return &envPlace{ID: e.shared.Shared, Path: rel}
}

// sees checks that a machine has the shared folder at open. Work must never
// start on a copy of a project that is meant to be one.
func (e *Envs) sees(ctx context.Context, st EnvStatus, at *envPlace) (EnvStatus, error) {
	if st.Shared == at.ID {
		return st, nil
	}
	// What was found may be a minute old, and the folder open by now.
	if now := e.probe(ctx, []string{st.Addr}); len(now) == 1 {
		st = now[0]
	}
	if st.Shared == at.ID {
		return st, nil
	}
	why := st.SharedProblem
	switch {
	case st.Shared != "":
		why = "it has another shared folder open"
	case why == "":
		why = "its axon is too old or still starting; update it and try again"
	}
	return st, fmt.Errorf("this project is in the shared folder, which is not open on %s: %s", st.Name, why)
}

// relativeDir turns a folder of this project written as a path of this
// machine into one that means the same on another.
func (e *Envs) relativeDir(dir string) string {
	if e.Local == "" || !filepath.IsAbs(dir) || strings.HasPrefix(dir, "~") {
		return dir
	}
	if rel, ok := inside(e.Local, dir); ok {
		return rel
	}
	return dir
}
