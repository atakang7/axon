// Package undo keeps a copy of a folder from before and after each piece of
// work, so that work can be taken back.
//
// The copies are git trees in a store of our own. The user's repository, its
// index, branches and history are never written to, and a folder that is no
// repository works the same.
package undo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/proctree"
)

// Store holds the copies of all folders, under Dir.
type Store struct {
	Dir string
	// Not lists folders that are not copied unless they are a git repository,
	// such as the one all projects are in. The home folder and a drive's root
	// never are.
	Not []string

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

var (
	saveFor  = 20 * time.Second
	keepFor  = 30 * 24 * time.Hour
	maxFiles = 50_000
	maxBytes = int64(1 << 30)
)

// ErrTooBig means that a folder is no project, or too large to copy.
var ErrTooBig = errors.New("this folder is no project, or too large to keep a copy of")

// ChangedSinceError lists files that were changed again after the work that is
// to be undone. Nothing was touched.
type ChangedSinceError struct{ Files []string }

func (e *ChangedSinceError) Error() string {
	return "changed again since then: " + strings.Join(short(e.Files, 3), ", ")
}

// HalfwayError lists files that may be neither as they were nor as they were
// before the work. Both copies are still there, so undoing again can mend it.
type HalfwayError struct {
	Files []string
	Err   error
}

func (e *HalfwayError) Error() string { return "undo failed halfway: " + e.Err.Error() }
func (e *HalfwayError) Unwrap() error { return e.Err }

// never is what is made again by a tool and costs too much to copy.
const never = `.git/
node_modules/
.venv/
venv/
__pycache__/
.next/
.cache/
.DS_Store
`

// Save copies the folder as it is now and returns the copy's name. The same
// content has the same name.
func (s *Store) Save(ctx context.Context, dir string) (string, error) {
	r, err := s.open(ctx, dir)
	if err != nil {
		return "", err
	}
	defer r.lock.Unlock()
	ctx, cancel := context.WithTimeout(ctx, saveFor)
	defer cancel()
	return r.save(ctx)
}

// Changed lists the files that differ between two copies.
func (s *Store) Changed(ctx context.Context, dir, from, to string) ([]string, error) {
	r, err := s.open(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer r.lock.Unlock()
	return r.changed(ctx, from, to)
}

// Diff is what changed between two copies, as a summary and as a patch.
func (s *Store) Diff(ctx context.Context, dir, from, to string) (stat, patch string, err error) {
	r, err := s.open(ctx, dir)
	if err != nil {
		return "", "", err
	}
	defer r.lock.Unlock()
	if stat, err = r.git(ctx, nil, "diff", "--no-renames", "--stat", from, to); err != nil {
		return "", "", err
	}
	patch, err = r.git(ctx, nil, "diff", "--no-renames", "--no-ext-diff", from, to)
	return strings.TrimSpace(stat), strings.TrimSpace(patch), err
}

// Undo takes back what changed between two copies and returns those files.
// Everything else in the folder stays as it is. When one of the files was
// changed again since, it touches nothing and says which: *ChangedSinceError.
// With anyway it takes them back too.
func (s *Store) Undo(ctx context.Context, dir, from, to string, anyway bool) ([]string, error) {
	r, err := s.open(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer r.lock.Unlock()
	files, err := r.changed(ctx, from, to)
	if err != nil || len(files) == 0 {
		return nil, err
	}
	now, err := r.save(ctx)
	if err != nil {
		return nil, err
	}
	later, err := r.changed(ctx, to, now)
	if err != nil {
		return nil, err
	}
	again := map[string]bool{}
	for _, f := range later {
		again[f] = true
	}
	var clash []string
	for _, f := range files {
		if again[f] {
			clash = append(clash, f)
		}
	}
	if len(clash) > 0 && !anyway {
		return nil, &ChangedSinceError{Files: clash}
	}
	if err := r.put(ctx, from, files); err != nil {
		// Half taken back would be worse than not at all.
		if back := r.put(context.WithoutCancel(ctx), now, files); back != nil {
			return nil, &HalfwayError{Files: files, Err: errors.Join(err, back)}
		}
		return nil, err
	}
	return files, nil
}

type repo struct {
	dir, store string
	lock       *sync.Mutex
}

// Shared is whether dir is no project of its own, but where many things are,
// such as the home folder.
func (s *Store) Shared(dir string) bool {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return s.shared(dir)
}

func (s *Store) shared(dir string) bool {
	home, _ := os.UserHomeDir()
	never := []string{home, filepath.VolumeName(dir) + string(filepath.Separator)}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil { // else it is a project itself
		never = append(never, s.Not...)
	}
	for _, no := range never {
		if no == "" {
			continue
		}
		if real, err := filepath.EvalSymlinks(no); err == nil {
			no = real
		}
		if rel, err := filepath.Rel(dir, no); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true // it is that folder, or holds it
		}
	}
	return false
}

// open returns the folder's own store, locked.
func (s *Store) open(ctx context.Context, dir string) (*repo, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if fi, err := os.Stat(dir); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, errors.New(dir + " is not a folder")
	}
	if s.shared(dir) {
		return nil, ErrTooBig
	}
	sum := sha256.Sum256([]byte(dir))
	r := &repo{dir: dir, store: filepath.Join(s.Dir, hex.EncodeToString(sum[:8])+".git")}
	s.mu.Lock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	if r.lock = s.locks[dir]; r.lock == nil {
		r.lock = &sync.Mutex{}
		s.locks[dir] = r.lock
	}
	s.mu.Unlock()
	r.lock.Lock()
	if err := r.ready(ctx); err != nil {
		r.lock.Unlock()
		return nil, err
	}
	return r, nil
}

func (r *repo) ready(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(r.store, "ready")); err == nil {
		return nil
	}
	_ = os.RemoveAll(r.store)
	if err := os.MkdirAll(r.store, 0o700); err != nil {
		return err
	}
	cmd := proctree.Command(ctx, "git", "init", "-q", "--bare", r.store)
	cmd.Env = cleanEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git init: %w: %s", err, bytes.TrimSpace(out))
	}
	for _, kv := range [][2]string{{"core.bare", "false"}, {"core.autocrlf", "false"}, {"core.safecrlf", "false"},
		{"core.longpaths", "true"}, {"gc.auto", "0"}, {"core.fsmonitor", "false"}} {
		if _, err := r.git(ctx, nil, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(r.store, "info"), 0o700); err != nil {
		return err
	}
	// Bytes go in and come out as they are, whatever the project's own
	// .gitattributes ask for.
	if err := os.WriteFile(filepath.Join(r.store, "info", "attributes"), []byte("* -text -filter -ident -working-tree-encoding\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(r.store, "info", "exclude"), []byte(never), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.store, "ready"), nil, 0o600)
}

func (r *repo) save(ctx context.Context) (string, error) {
	if _, err := os.Stat(filepath.Join(r.store, "index")); err != nil {
		if err := r.fits(ctx); err != nil {
			return "", err
		}
	}
	_ = os.Remove(filepath.Join(r.store, "index.lock")) // left by a crash: we hold the lock
	r.tidy(ctx)
	if _, err := r.git(ctx, nil, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	tree, err := r.git(ctx, nil, "write-tree")
	return strings.TrimSpace(tree), err
}

// tidy lets go, once a day, of copies older than keepFor. What the folder
// holds now stays.
func (r *repo) tidy(ctx context.Context) {
	mark := filepath.Join(r.store, "ready")
	if fi, err := os.Stat(mark); err != nil || time.Since(fi.ModTime()) < 24*time.Hour {
		return
	}
	now := time.Now()
	_ = os.Chtimes(mark, now, now)
	_, _ = r.git(ctx, nil, "prune", "--expire="+now.Add(-keepFor).Format(time.RFC3339))
	others, _ := filepath.Glob(filepath.Join(filepath.Dir(r.store), "*.git"))
	for _, o := range others { // folders nobody works in any more
		if fi, err := os.Stat(filepath.Join(o, "ready")); err == nil && now.Sub(fi.ModTime()) > keepFor {
			_ = os.RemoveAll(o)
		}
	}
}

// fits looks at the size of a folder before the first copy.
func (r *repo) fits(ctx context.Context) error {
	files, size := 0, int64(0)
	skip := map[string]bool{}
	for _, n := range strings.Fields(never) {
		skip[strings.TrimSuffix(n, "/")] = true
	}
	return filepath.WalkDir(r.dir, func(_ string, d fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ErrTooBig
		case err != nil:
			return nil // git says it if it matters
		case d.IsDir() && skip[d.Name()]:
			return filepath.SkipDir
		case d.Type().IsRegular():
			files++
			if info, err := d.Info(); err == nil {
				size += info.Size()
			}
		}
		if files > maxFiles || size > maxBytes {
			return ErrTooBig
		}
		return nil
	})
}

func (r *repo) changed(ctx context.Context, from, to string) ([]string, error) {
	if from == to {
		return nil, nil
	}
	out, err := r.git(ctx, nil, "diff-tree", "-r", "-z", "--no-renames", "--name-only", from, to)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return files, nil
}

// put makes the given files what they are in a copy, and removes those that
// are not in it. On Windows a file that another program reads (an editor, a
// virus scan) can't be changed for a moment, so it tries for two seconds.
func (r *repo) put(ctx context.Context, tree string, files []string) error {
	err := r.putOnce(ctx, tree, files)
	for end := time.Now().Add(2 * time.Second); err != nil && ctx.Err() == nil && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
		err = r.putOnce(ctx, tree, files)
	}
	return err
}

func (r *repo) putOnce(ctx context.Context, tree string, files []string) error {
	out, err := r.git(ctx, nil, "ls-tree", "-r", "-z", "--name-only", tree)
	if err != nil {
		return err
	}
	in := map[string]bool{}
	for _, f := range strings.Split(out, "\x00") {
		in[f] = true
	}
	// Removed first: a file may be where a folder has to be, or the reverse.
	var back []string
	for _, f := range files {
		if in[f] {
			back = append(back, f)
			continue
		}
		at := filepath.Join(r.dir, filepath.FromSlash(f))
		if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
			if _, serr := os.Lstat(at); serr == nil {
				return err
			}
		}
		for up := filepath.Dir(at); len(up) > len(r.dir); up = filepath.Dir(up) {
			if os.Remove(up) != nil { // only goes when empty
				break
			}
		}
	}
	if len(back) == 0 {
		return nil
	}
	_, err = r.git(ctx, strings.NewReader(strings.Join(back, "\x00")),
		"--literal-pathspecs", "checkout", "-f", tree, "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

func (r *repo) git(ctx context.Context, in *strings.Reader, args ...string) (string, error) {
	cmd := proctree.Command(ctx, "git", append([]string{"-c", "core.quotepath=off", "--git-dir=" + r.store, "--work-tree=" + r.dir}, args...)...)
	cmd.Dir, cmd.Env = r.dir, cleanEnv()
	if in != nil {
		cmd.Stdin = in
	}
	var out, bad bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(bad.String()))
	}
	return out.String(), nil
}

// cleanEnv keeps a git of the user's own, or its settings, out of ours.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
}

func short(files []string, n int) []string {
	if len(files) <= n {
		return files
	}
	return append(append([]string{}, files[:n]...), fmt.Sprintf("and %d more", len(files)-n))
}
