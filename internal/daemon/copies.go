package daemon

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// A workCopy is what this machine knows about its copy of a project while
// commands work in it: which files came from the project, so that every other
// file there is a command's work. Without it, a second command that starts
// would undo what the first one is making.
type workCopy struct {
	root string

	mu    sync.Mutex
	work  map[string]*time.Timer // the commands at work; a timer runs once one ended
	given map[string]mirrorFile  // what the project holds, once a command has worked
}

// made is what commands did to a project's copy: the files they wrote, and
// the ones they removed as the project held them.
type made struct {
	Files map[string]mirrorFile `json:"files"`
	Gone  map[string]mirrorFile `json:"gone"`
}

func (d *Daemon) copyAt(root string) *workCopy {
	c, _ := d.copies.LoadOrStore(root, &workCopy{root: root, work: map[string]*time.Timer{}})
	return c.(*workCopy)
}

// begin notes that a command works in the copy now.
func (c *workCopy) begin(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.work) == 0 {
		c.given, _ = scanTree(c.root)
	}
	c.work[id] = nil
}

// ended tells what commands made so far. The copy waits for the caller to
// have fetched it, but not forever.
func (c *workCopy) ended(id string) *made {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.work[id]; ok { // or its caller left
		c.work[id] = time.AfterFunc(mirrorTimeout, func() { c.done(id, made{}) })
	}
	m := &made{Files: map[string]mirrorFile{}, Gone: map[string]mirrorFile{}}
	now, err := scanTree(c.root)
	if err != nil {
		return m
	}
	for p, f := range now {
		if g, ok := c.given[p]; !ok || !g.same(f) {
			m.Files[p] = f
		}
	}
	for p, f := range c.given {
		if _, ok := now[p]; !ok {
			m.Gone[p] = f
		}
	}
	return m
}

// done notes that the project holds what a command made.
func (c *workCopy) done(id string, m made) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.work[id]
	if !ok {
		return
	}
	if t != nil {
		t.Stop()
	}
	delete(c.work, id)
	for p, f := range m.Files {
		c.given[p] = f
	}
	for p := range m.Gone {
		delete(c.given, p)
	}
}

// holds lists the copy's files that came from the project: a file that is
// still a command's work is not missing there, it has not arrived yet. What an
// ended command left without anybody fetching it is listed as unlike any other
// file, so the project's own takes its place.
func (c *workCopy) holds() (map[string]mirrorFile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now, err := scanTree(c.root)
	if c.given == nil {
		return now, err
	}
	for p, f := range now {
		if g, ok := c.given[p]; ok && g.same(f) {
			continue
		}
		if len(c.work) > 0 {
			delete(now, p)
		} else {
			now[p] = mirrorFile{Size: -1}
		}
	}
	return now, err
}

// place lets the project change a file of the copy, unless a command at work
// has changed it.
func (c *workCopy) place(rel string, change func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.given == nil {
		return change()
	}
	full := filepath.Join(c.root, filepath.FromSlash(rel))
	now, here := fileAt(full)
	if was, ok := c.given[rel]; len(c.work) > 0 && (ok != here || !was.same(now)) {
		return nil
	}
	err := change()
	if now, here = fileAt(full); here {
		c.given[rel] = now
	} else {
		delete(c.given, rel)
	}
	return err
}

func (d *Daemon) handleMirrorDone(w http.ResponseWriter, r *http.Request) {
	var req mirrorDone
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "need ws and work", http.StatusBadRequest)
		return
	}
	root, err := mirrorRoot(req.WS)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	d.copyAt(root).done(req.Work, req.Made)
	writeJSON(w, map[string]bool{"ok": true})
}

// mirrorDone tells a daemon that what a command made has arrived.
type mirrorDone struct {
	WS   string `json:"ws"`
	Work string `json:"work"`
	Made made   `json:"made"`
}

// arriving starts the name of a file that is not whole yet.
const arriving = ".axon-arriving-"

// receive puts what r holds at dest once all of it is there, so a cut line
// leaves the old file. A file that was there keeps its mode. settle, when not
// nil, decides whether the new file takes its place.
func receive(dest string, r io.Reader, mode os.FileMode, at time.Time, settle func(change func() error) error) (int64, error) {
	if real, err := filepath.EvalSymlinks(dest); err == nil && settle == nil {
		dest = real
	}
	old, err := os.Stat(dest)
	if err == nil && old.IsDir() {
		if settle == nil || os.Remove(dest) != nil {
			return 0, errors.New(dest + " is a folder")
		}
		old = nil
	} else if err != nil {
		old = nil
	}
	if old != nil && !old.Mode().IsRegular() && settle == nil {
		f, err := os.OpenFile(dest, os.O_WRONLY, 0) // a device or a pipe
		if err != nil {
			return 0, err
		}
		n, err := io.Copy(f, r)
		return n, errors.Join(err, f.Close())
	}
	tmp := filepath.Join(filepath.Dir(dest), arriving+rand.Text())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp)
	n, err := io.Copy(f, r)
	if err = errors.Join(err, f.Close()); err != nil {
		return n, err
	}
	if old != nil {
		if err := os.Chmod(tmp, old.Mode().Perm()); err != nil {
			return n, err
		}
	}
	if !at.IsZero() {
		_ = os.Chtimes(tmp, at, at)
	}
	change := func() error { return atomicfile.Replace(tmp, dest) }
	if settle == nil {
		return n, change()
	}
	return n, settle(change)
}

func isArriving(name string) bool { return strings.HasPrefix(name, arriving) }
