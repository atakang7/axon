package daemon

// env_mirror.go: the shared project folder, with nothing to set up. Before a
// command runs on another machine, axon copies the project's changed files
// there (one tar stream); after it, it copies back what the command changed.
// The other machine keeps the copy in ~/.axon/mirror/<workspace>, so the next
// command sends only what changed since.
//
//	axon (project folder) ──manifest──▶ daemon
//	                       ──tar in──▶  ~/.axon/mirror/<ws>   command runs here
//	                       ◀──tar out──
//
// Folders that hold per-machine builds (node_modules, .venv, …) stay on each
// machine: a remote install there is kept, never overwritten or deleted.

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const mirrorMaxFile = 64 << 20

// mirrorDeletions is a tar entry that lists paths to remove, one per line.
const mirrorDeletions = ".axon-mirror-delete"

var mirrorSkipDirs = map[string]bool{
	"node_modules": true, ".venv": true, "venv": true, "__pycache__": true,
	".next": true, ".gradle": true, ".terraform": true, ".cache": true,
}

type mirrorFile struct {
	Size int64 `json:"size"`
	Mod  int64 `json:"mod"` // unix seconds
	// Micro is the microsecond within that second, counted from one; an older
	// axon doesn't tell it.
	Micro int `json:"micro,omitempty"`
}

// same reports whether nothing speaks for two files being different.
func (f mirrorFile) same(g mirrorFile) bool {
	return f.Size == g.Size && f.Mod == g.Mod && (f.Micro == g.Micro || f.Micro == 0 || g.Micro == 0)
}

// aFile describes a file that is copied; others are left where they are.
func aFile(info fs.FileInfo) (mirrorFile, bool) {
	at := info.ModTime()
	return mirrorFile{Size: info.Size(), Mod: at.Unix(), Micro: at.Nanosecond()/1000 + 1},
		info.Mode().IsRegular() && info.Size() <= mirrorMaxFile
}

func fileAt(path string) (mirrorFile, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return mirrorFile{}, false
	}
	if f, ok := aFile(info); ok {
		return f, true
	}
	return mirrorFile{}, false
}

// scanTree lists the regular files under root by slash path.
func scanTree(root string) (map[string]mirrorFile, error) {
	out := map[string]mirrorFile{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			return nil
		}
		if d.IsDir() {
			if p != root && mirrorSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || d.Name() == mirrorDeletions || isArriving(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		f, ok := aFile(info)
		if !ok {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		out[filepath.ToSlash(rel)] = f
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	return out, err
}

// safeJoin resolves a slash path from the other side inside root, or fails.
func safeJoin(root, rel string) (string, error) {
	clean := path.Clean("/" + rel)[1:]
	if clean == "" || clean != rel || strings.Contains(rel, "\\") || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", fmt.Errorf("bad path %q", rel)
	}
	return filepath.Join(root, filepath.FromSlash(clean)), nil
}

// writeTar streams files (and deletions) from root.
func writeTar(w io.Writer, root string, files []string, deletions []string) error {
	tw := tar.NewWriter(w)
	if len(deletions) > 0 {
		body := []byte(strings.Join(deletions, "\n"))
		if err := tw.WriteHeader(&tar.Header{Name: mirrorDeletions, Mode: 0o644, Size: int64(len(body)), Format: tar.FormatPAX}); err != nil {
			return err
		}
		if _, err := tw.Write(body); err != nil {
			return err
		}
	}
	for _, rel := range files {
		full, err := safeJoin(root, rel)
		if err != nil {
			return err
		}
		f, err := os.Open(full)
		if err != nil {
			continue // gone since the scan
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			continue
		}
		hdr := &tar.Header{Name: rel, Mode: int64(info.Mode().Perm()), Size: info.Size(), ModTime: info.ModTime(), Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			f.Close()
			return err
		}
		_, err = io.CopyN(tw, f, info.Size())
		f.Close()
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

// readTar writes a tar stream's files under root, keeping their times, and
// applies its deletions. place, when not nil, decides about each change. One
// file that can't be written doesn't keep the others from arriving.
func readTar(r io.Reader, root string, place func(rel string, change func() error) error) (int, error) {
	if place == nil {
		place = func(_ string, change func() error) error { return change() }
	}
	// Whatever links the folder holds, nothing is changed outside it.
	inside, err := os.OpenRoot(root)
	if err != nil {
		return 0, err
	}
	defer inside.Close()
	tr := tar.NewReader(r)
	n := 0
	var bad error
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return n, bad
		}
		if err != nil {
			return n, err
		}
		if hdr.Name == mirrorDeletions {
			body, err := io.ReadAll(io.LimitReader(tr, 16<<20))
			if err != nil {
				return n, err
			}
			for _, rel := range strings.Split(string(body), "\n") {
				if _, err := safeJoin(root, rel); err == nil {
					_ = place(rel, func() error { return inside.Remove(filepath.FromSlash(rel)) })
				}
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		full, err := safeJoin(root, hdr.Name)
		if err == nil {
			err = inside.MkdirAll(filepath.Dir(filepath.FromSlash(hdr.Name)), 0o755)
		}
		if err == nil {
			_, err = receive(full, tr, os.FileMode(hdr.Mode).Perm()|0o600, hdr.ModTime,
				func(change func() error) error { return place(hdr.Name, change) })
		}
		if err != nil {
			if bad == nil {
				bad = err
			}
			continue
		}
		n++
	}
}

// ---------------------------------------------------------------------------
// Daemon
// ---------------------------------------------------------------------------

var mirrorID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,120}$`)

// mirrorRoot is where a workspace's copy lives on this machine.
func mirrorRoot(ws string) (string, error) {
	if !mirrorID.MatchString(ws) || strings.Contains(ws, "..") {
		return "", fmt.Errorf("bad workspace %q", ws)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".axon", "mirror", ws), nil
}

func (d *Daemon) handleMirrorManifest(w http.ResponseWriter, r *http.Request) {
	root, err := mirrorRoot(r.URL.Query().Get("ws"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	list := func() (map[string]mirrorFile, error) { return scanTree(root) }
	if r.URL.Query().Has("given") {
		list = d.copyAt(root).holds
	}
	files, err := list()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, files)
}

func (d *Daemon) handleMirrorIn(w http.ResponseWriter, r *http.Request) {
	root, err := mirrorRoot(r.URL.Query().Get("ws"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	n, err := readTar(r.Body, root, d.copyAt(root).place)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]int{"files": n})
}

func (d *Daemon) handleMirrorOut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WS    string   `json:"ws"`
		Files []string `json:"files"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "need ws and files", http.StatusBadRequest)
		return
	}
	root, err := mirrorRoot(req.WS)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	writeTar(w, root, req.Files, nil)
}

// ---------------------------------------------------------------------------
// Client
// ---------------------------------------------------------------------------

// workspaceID names this axon's project folder on other machines: readable,
// and unique per machine and path.
func workspaceID(local string) string {
	abs, _ := filepath.Abs(local)
	host, _ := os.Hostname()
	sum := sha256.Sum256([]byte(strings.ToLower(host + "|" + abs)))
	name := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(filepath.Base(abs), "_")
	if len(name) > 60 {
		name = name[:60]
	}
	return name + "-" + hex.EncodeToString(sum[:])[:12]
}

func (e *Envs) mirrorManifest(ctx context.Context, addr, ws, more string) (map[string]mirrorFile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/mirror/manifest?ws="+ws+more, nil)
	if err != nil {
		return nil, err
	}
	resp, err := e.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	files := map[string]mirrorFile{}
	return files, json.NewDecoder(resp.Body).Decode(&files)
}

func (e *Envs) do(req *http.Request) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+e.Token)
	resp, err := e.client().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, fmt.Errorf("%s %s: %s", req.URL.Host, req.URL.Path, strings.TrimSpace(string(msg)))
	}
	return resp, nil
}

// pushMirror makes the other machine's copy match this project folder and
// returns what both now hold.
func (e *Envs) pushMirror(ctx context.Context, addr, ws string) (map[string]mirrorFile, error) {
	// First there, then here: what it holds by then has arrived here, so a
	// file missing here was removed here.
	remote, err := e.mirrorManifest(ctx, addr, ws, "&given")
	if err != nil {
		return nil, err
	}
	local, err := scanTree(e.Local)
	if err != nil {
		return nil, err
	}
	var send, gone []string
	for p, f := range local {
		if g, ok := remote[p]; !ok || !g.same(f) {
			send = append(send, p)
		}
	}
	for p := range remote {
		if _, ok := local[p]; !ok {
			gone = append(gone, p)
		}
	}
	if len(send) == 0 && len(gone) == 0 {
		return local, nil
	}
	var buf bytes.Buffer
	if err := writeTar(&buf, e.Local, send, gone); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/mirror/in?ws="+ws, &buf)
	if err != nil {
		return nil, err
	}
	resp, err := e.do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	return local, nil
}

// pullMade brings back what commands made in the other machine's copy, and
// tells it that it arrived.
func (e *Envs) pullMade(ctx context.Context, addr, ws, work string, m made) error {
	for p, was := range m.Gone {
		full, err := safeJoin(e.Local, p)
		if err != nil {
			continue
		}
		// One that was changed here in the meantime is not the one removed there.
		if now, ok := fileAt(full); ok && now.same(was) {
			os.Remove(full)
		}
	}
	var want []string
	for p := range m.Files {
		want = append(want, p)
	}
	if err := e.fetchMirror(ctx, addr, ws, want); err != nil {
		return err
	}
	resp, err := e.post(ctx, addr, "/mirror/done", mirrorDone{WS: ws, Work: work, Made: m})
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// pullMirror asks an axon too old to tell what a command made; it brings back what a command changed in the other machine's copy:
// new and changed files, and files it removed.
func (e *Envs) pullMirror(ctx context.Context, addr, ws string, before map[string]mirrorFile) error {
	remote, err := e.mirrorManifest(ctx, addr, ws, "")
	if err != nil {
		return err
	}
	var want []string
	for p, f := range remote {
		if b, ok := before[p]; !ok || !b.same(f) {
			want = append(want, p)
		}
	}
	for p := range before {
		if _, ok := remote[p]; !ok {
			if full, err := safeJoin(e.Local, p); err == nil {
				os.Remove(full)
			}
		}
	}
	return e.fetchMirror(ctx, addr, ws, want)
}

// fetchMirror copies files of the other machine's copy into this project.
func (e *Envs) fetchMirror(ctx context.Context, addr, ws string, want []string) error {
	if len(want) == 0 {
		return nil
	}
	body, _ := json.Marshal(map[string]any{"ws": ws, "files": want})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/mirror/out", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = readTar(resp.Body, e.Local, nil)
	return err
}

// mirrorTimeout bounds one copy each way.
const mirrorTimeout = 5 * time.Minute
