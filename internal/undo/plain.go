package undo

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// A computer without git gets the same undo from copies made here: each
// content once, compressed, under its own hash, and for each copy of the folder
// one list of what was in it.

// plainMark starts the name of such a copy.
const plainMark = "plain-"

var hasGit = func() bool { _, err := exec.LookPath("git"); return err == nil }

// entry is one file in a copy.
type entry struct {
	Hash string      `json:"h"`
	Mode fs.FileMode `json:"m"` // permissions, and whether it is a link
	Size int64       `json:"s,omitempty"`
}

func (e entry) same(o entry) bool {
	const kind = fs.ModeSymlink | 0o100 // what git looks at too
	return e.Hash == o.Hash && e.Mode&kind == o.Mode&kind
}

// seen is a file as it was when it was last copied. While size and time stay
// the same it isn't read again.
type seen struct {
	entry
	Time int64 `json:"t"`
}

type plainIndex struct {
	At    int64           `json:"at"`
	Files map[string]seen `json:"files"`
}

func (r *repo) blob(hash string) string { return filepath.Join(r.store, "blobs", hash[:2], hash[2:]) }
func (r *repo) list(tree string) string {
	return filepath.Join(r.store, "trees", strings.TrimPrefix(filepath.Base(tree), plainMark))
}

func (r *repo) plainReady() error {
	mark := filepath.Join(r.store, "ready")
	if _, err := os.Stat(mark); !errors.Is(err, fs.ErrNotExist) {
		return err // held for a moment is no reason to throw the copies away
	}
	_ = os.RemoveAll(r.store)
	if err := os.MkdirAll(filepath.Join(r.store, "trees"), 0o700); err != nil {
		return err
	}
	return os.WriteFile(mark, nil, 0o600)
}

func (r *repo) plainSave(ctx context.Context) (string, error) {
	at := filepath.Join(r.store, "index")
	if _, err := os.Stat(at); err != nil {
		if err := r.fits(ctx); err != nil {
			return "", err
		}
	}
	was, err := atomicfile.Load[plainIndex](at)
	if err != nil {
		return "", err
	}
	r.plainTidy(was)
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return "", err
	}
	defer root.Close()

	now := plainIndex{At: time.Now().UnixNano(), Files: map[string]seen{}}
	files, unread, out, err := r.walk(ctx, was)
	if err != nil {
		return "", err
	}
	var todo []string
	for f, info := range files {
		is := seen{Time: info.ModTime().UnixNano()}
		is.Mode, is.Size = info.Mode()&(fs.ModeSymlink|fs.ModePerm), info.Size()
		old, known := was.Files[f]
		// One written just as it was copied may have changed within the same tick.
		if known && old.Time == is.Time && old.Size == is.Size && old.Mode&fs.ModeSymlink == is.Mode&fs.ModeSymlink &&
			was.At-old.Time > int64(2*time.Second) {
			if _, err := os.Stat(r.blob(old.Hash)); err == nil {
				is.Hash = old.Hash
			}
		}
		if now.Files[f] = is; is.Hash == "" {
			todo = append(todo, f)
		}
	}

	var (
		mu     sync.Mutex
		broken error // our own store can't be written
		wg     sync.WaitGroup
		next   = make(chan string)
	)
	for range min(8, 2*runtime.NumCPU()) {
		wg.Go(func() {
			for f := range next {
				hash, readErr, err := r.keep(root, f, files[f].Mode()&fs.ModeSymlink != 0, len(todo) <= 200)
				mu.Lock()
				is := now.Files[f]
				is.Hash = hash
				switch {
				case err != nil:
					broken = errors.Join(broken, err)
				case readErr == nil:
					now.Files[f] = is
				default:
					delete(now.Files, f)
					if !errors.Is(readErr, fs.ErrNotExist) {
						unread = append(unread, f)
					}
				}
				mu.Unlock()
			}
		})
	}
	for _, f := range todo {
		mu.Lock()
		stop := broken != nil || ctx.Err() != nil
		mu.Unlock()
		if stop {
			break
		}
		next <- f
	}
	close(next)
	wg.Wait()
	if err := errors.Join(broken, ctx.Err()); err != nil {
		if broken == nil {
			// Out of time on a large folder: the next copy goes on from here.
			for f, is := range now.Files {
				if is.Hash == "" {
					delete(now.Files, f)
				}
			}
			for f, is := range was.Files {
				if _, there := now.Files[f]; !there {
					now.Files[f] = is
				}
			}
			if b, jerr := json.Marshal(now); jerr == nil {
				_ = atomicfile.Save(at, b)
			}
		}
		return "", err
	}

	tree := make(map[string]entry, len(now.Files))
	for f, is := range now.Files {
		tree[f] = is.entry
	}
	name, err := r.keepList(tree)
	if err == nil {
		err = r.leaveOut(name, out)
	}
	if err != nil {
		return "", err
	}
	// What can't be read now was still copied before: it stays one of ours.
	for _, f := range unread {
		for old, is := range was.Files {
			if within(old, []string{f}) {
				is.Time = 0
				now.Files[old] = is
			}
		}
	}
	b, err := json.Marshal(now)
	if err != nil {
		return "", err
	}
	if err := atomicfile.Save(at, b); err != nil {
		return "", err
	}
	if len(unread) == 0 {
		return name, nil
	}
	sort.Strings(unread)
	return r.withUnread(name, strings.Join(unread, "\x00")+"\x00")
}

// keepList writes down what is in a copy and returns the copy's name.
func (r *repo) keepList(tree map[string]entry) (string, error) {
	b, err := json.Marshal(tree) // in order of name
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	name := plainMark + hex.EncodeToString(sum[:])
	now := time.Now()
	if os.Chtimes(r.list(name), now, now) == nil {
		if _, err := r.tree(name); err == nil {
			return name, nil
		}
	}
	var small bytes.Buffer
	z, _ := flate.NewWriter(&small, flate.BestSpeed)
	_, _ = z.Write(b)
	_ = z.Close()
	return name, atomicfile.Save(r.list(name), small.Bytes())
}

// tree is what was in a copy.
func (r *repo) tree(name string) (map[string]entry, error) {
	if !strings.HasPrefix(name, plainMark) {
		return nil, errors.New("this copy was made with git, which is not here any more")
	}
	f, err := os.Open(r.list(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(flate.NewReader(f))
	if err != nil {
		return nil, fmt.Errorf("the copy is damaged: %w", err)
	}
	if sum := sha256.Sum256(b); plainMark+hex.EncodeToString(sum[:]) != name {
		return nil, errors.New("the copy is damaged")
	}
	tree := map[string]entry{}
	return tree, json.Unmarshal(b, &tree)
}

// keep copies one file's content and returns its hash. readErr is the file's
// fault, err our own store's.
func (r *repo) keep(root *os.Root, f string, link, sync bool) (hash string, readErr, err error) {
	var from io.Reader
	if link {
		to, err := root.Readlink(filepath.FromSlash(f))
		if err != nil {
			return "", err, nil
		}
		from = strings.NewReader(to)
	} else {
		file, err := root.Open(filepath.FromSlash(f))
		if err != nil {
			return "", err, nil
		}
		defer file.Close()
		from = file
	}
	// Most files are small and mostly kept already: then nothing is written.
	start, err := io.ReadAll(io.LimitReader(from, 1<<20))
	if err != nil {
		return "", err, nil
	}
	if len(start) < 1<<20 {
		sum := sha256.Sum256(start)
		hash = hex.EncodeToString(sum[:])
		if fi, err := os.Stat(r.blob(hash)); err == nil && fi.Size() > 0 {
			return hash, nil, nil
		}
	}
	from = io.MultiReader(bytes.NewReader(start), from)
	tmp, err := os.CreateTemp(r.store, "new-*")
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone already when all went well
	defer tmp.Close()
	sum, z := sha256.New(), (*flate.Writer)(nil)
	if z, err = flate.NewWriter(tmp, flate.BestSpeed); err != nil {
		return "", nil, err
	}
	buf := make([]byte, 64<<10)
	for {
		n, rerr := from.Read(buf)
		sum.Write(buf[:n])
		if _, err := z.Write(buf[:n]); err != nil {
			return "", nil, err
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr, nil
		}
	}
	if err := z.Close(); err != nil {
		return "", nil, err
	}
	hash = hex.EncodeToString(sum.Sum(nil))
	at := r.blob(hash)
	if fi, err := os.Stat(at); err == nil && fi.Size() > 0 {
		return hash, nil, nil
	}
	if sync { // the very first copy of a large folder would take minutes
		if err := tmp.Sync(); err != nil {
			return "", nil, err
		}
	}
	if err := tmp.Close(); err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		return "", nil, err
	}
	return hash, nil, atomicfile.Replace(tmp.Name(), at)
}

// content writes what a file held to w, and fails if it isn't exactly that.
func (r *repo) content(e entry, w io.Writer) error {
	f, err := os.Open(r.blob(e.Hash))
	if err != nil {
		return err
	}
	defer f.Close()
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(w, sum), flate.NewReader(f))
	if _, own := errors.AsType[flate.CorruptInputError](err); own || errors.Is(err, io.ErrUnexpectedEOF) ||
		err == nil && hex.EncodeToString(sum.Sum(nil)) != e.Hash {
		_ = f.Close()
		_ = os.Remove(r.blob(e.Hash)) // so that the next copy keeps it anew
		return errors.New("the copy is damaged")
	}
	return err
}

// halfway is the folder in which files wait until all of them can go back.
const halfway = ".axon-undo-"

// walk lists the folder's files, without what is never copied and what the
// project's .gitignore files leave out, unless it was copied before. The last
// list is what those left out.
func (r *repo) walk(ctx context.Context, was *plainIndex) (map[string]fs.FileInfo, []string, []string, error) {
	kept := map[string]bool{} // folders with something in them that was copied before
	for f := range was.Files {
		for d := path.Dir(f); d != "." && !kept[d]; d = path.Dir(d) {
			kept[d] = true
		}
	}
	skip := map[string]bool{}
	for _, n := range strings.Fields(never) {
		skip[strings.TrimSuffix(n, "/")] = true
	}
	files, size := map[string]fs.FileInfo{}, int64(0)
	var unread, left []string
	var into func(dir string, rules ignores, ignored bool) error
	into = func(dir string, rules ignores, ignored bool) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		all, err := os.ReadDir(filepath.Join(r.dir, filepath.FromSlash(dir)))
		if err != nil {
			if dir == "" {
				return err
			}
			if !errors.Is(err, fs.ErrNotExist) && !ignored {
				unread = append(unread, dir+"/")
			}
			return nil
		}
		if dir != "" { // a project of its own is never touched, as with git
			if _, err := os.Lstat(filepath.Join(r.dir, filepath.FromSlash(dir), ".git")); err == nil {
				if !ignored {
					unread = append(unread, dir+"/")
				}
				return nil
			}
		}
		if b, err := os.ReadFile(filepath.Join(r.dir, filepath.FromSlash(dir), ".gitignore")); err == nil {
			rules = rules.and(dir, string(b))
		}
		for _, d := range all {
			f := path.Join(dir, d.Name())
			if skip[d.Name()] || dir == "" && strings.HasPrefix(d.Name(), halfway) {
				continue
			}
			out := ignored || rules.out(f, d.IsDir())
			if d.IsDir() {
				if !out || kept[f] {
					if err := into(f, rules, out); err != nil {
						return err
					}
				} else {
					left = append(left, f+"/")
				}
				continue
			}
			if _, had := was.Files[f]; out && !had {
				left = append(left, f)
				continue
			}
			info, err := d.Info()
			if err != nil || !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0 {
				continue // gone meanwhile, or no file
			}
			files[f] = info
			if size += info.Size(); len(files) > maxFiles || size > maxBytes {
				return ErrTooBig
			}
		}
		return nil
	}
	err := into("", nil, false)
	return files, unread, left, err
}

func (r *repo) plainChanged(from, to string) ([]string, error) {
	a, err := r.tree(from)
	if err != nil {
		return nil, err
	}
	b, err := r.tree(to)
	if err != nil {
		return nil, err
	}
	var files []string
	for f, e := range a {
		if o, there := b[f]; !there || !e.same(o) {
			files = append(files, f)
		}
	}
	for f := range b {
		if _, there := a[f]; !there {
			files = append(files, f)
		}
	}
	return files, nil
}

// plainPut is putOnce for these copies. Everything is laid out beside the
// project first, so a damaged copy or a full disk is met before any file of
// the user's is touched. It never writes outside the folder, wherever a link
// in it leads.
func (r *repo) plainPut(tree string, files []string) error {
	was, err := r.tree(tree)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	wait := fmt.Sprintf("%s%d", halfway, time.Now().UnixNano())
	if err := root.Mkdir(wait, 0o700); err != nil {
		return err
	}
	defer func() { _ = root.RemoveAll(wait) }()
	ready := map[string]string{}
	for i, f := range files {
		e, there := was[f]
		if !there {
			continue
		}
		at := filepath.Join(wait, fmt.Sprint(i))
		if e.Mode&fs.ModeSymlink != 0 {
			var to strings.Builder
			if err := r.content(e, &to); err != nil {
				return err
			}
			if err := root.Symlink(to.String(), at); err != nil {
				return err
			}
		} else if err := r.layOut(root, e, at); err != nil {
			return err
		}
		ready[f] = at
	}
	for _, f := range files { // first, as a file may be where a folder has to be
		if ready[f] != "" {
			continue
		}
		at := filepath.FromSlash(f)
		if err := root.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
			if _, serr := root.Lstat(at); serr == nil {
				return err
			}
		}
		for up := filepath.Dir(at); up != "."; up = filepath.Dir(up) {
			if root.Remove(up) != nil { // only goes when empty
				break
			}
		}
	}
	for _, f := range files {
		if ready[f] == "" {
			continue
		}
		at := filepath.FromSlash(f)
		if err := root.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		if fi, err := root.Lstat(at); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o200 == 0 {
			_ = root.Chmod(at, 0o600) // Windows replaces no read-only file
		}
		if err := root.Rename(ready[f], at); err != nil {
			return err
		}
	}
	return nil
}

func (r *repo) layOut(root *os.Root, e entry, at string) error {
	f, err := root.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = r.content(e, f)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Chmod(at, e.Mode.Perm())
	}
	return err
}

// plainTidy lets go, once a day, of lists older than keepFor and of content
// that is in none that is left.
func (r *repo) plainTidy(now *plainIndex) {
	left, _ := filepath.Glob(filepath.Join(r.dir, halfway+"*")) // by a power cut: we hold the lock
	for _, l := range left {
		_ = os.RemoveAll(l)
	}
	half, _ := filepath.Glob(filepath.Join(r.store, "new-*"))
	for _, h := range half {
		_ = os.Remove(h)
	}
	if !r.daily() {
		return
	}
	used := map[string]bool{}
	for _, is := range now.Files {
		used[is.Hash] = true
	}
	lists, _ := os.ReadDir(filepath.Join(r.store, "trees"))
	for _, l := range lists {
		fi, err := l.Info()
		if err != nil {
			return
		}
		if time.Since(fi.ModTime()) > keepFor {
			_ = os.Remove(filepath.Join(r.store, "trees", l.Name()))
			continue
		}
		tree, err := r.tree(plainMark + l.Name())
		if err != nil {
			return // who knows what it still needs
		}
		for _, e := range tree {
			used[e.Hash] = true
		}
	}
	_ = filepath.WalkDir(filepath.Join(r.store, "blobs"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !used[filepath.Base(filepath.Dir(p))+d.Name()] {
			_ = os.Remove(p)
		}
		return nil
	})
}
