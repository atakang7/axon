package client

// mirror.go: client-side workspace mirroring around remote env_exec calls.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/daemon/mirror"
	"github.com/atakang7/axon/v2/daemon/trust"
)

func (e *Envs) mirrorManifest(ctx context.Context, addr, ws string) (map[string]mirror.File, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, trust.URL(addr)+"/mirror/manifest?held=1&ws="+ws, nil)
	if err != nil {
		return nil, err
	}
	resp, err := e.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	files := map[string]mirror.File{}
	return files, json.NewDecoder(resp.Body).Decode(&files)
}

func (e *Envs) do(req *http.Request) (*http.Response, error) {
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

// mirrored is what this folder held when it was copied out, so that what a
// command changed there can be told from what changed here meanwhile.
type mirrored struct {
	files map[string]mirror.File
	// fresh holds the exact times of files written in the second of the scan
	// or later: File counts whole seconds, which cannot tell those apart.
	fresh map[string]time.Time
}

// pushMirror makes the other machine's copy match this project folder and
// returns what both now hold.
func (e *Envs) pushMirror(ctx context.Context, addr, ws string) (mirrored, error) {
	before := mirrored{fresh: map[string]time.Time{}}
	taken := time.Now().Unix()
	local, err := mirror.ScanTree(e.Local)
	if err != nil {
		return before, err
	}
	mirror.Drop(local)
	for p := range local {
		if e.allow(filepath.Join(e.Local, filepath.FromSlash(p)), false) != nil {
			delete(local, p)
		}
	}
	before.files = local
	for p, f := range local {
		if f.Mod < taken {
			continue
		}
		if info, err := os.Lstat(filepath.Join(e.Local, filepath.FromSlash(p))); err == nil {
			before.fresh[p] = info.ModTime()
		}
	}
	remote, err := e.mirrorManifest(ctx, addr, ws)
	if err != nil {
		return before, err
	}
	var send, gone []string
	for p, f := range local {
		if remote[p] != f {
			send = append(send, p)
		}
	}
	mirror.Drop(remote)
	for p := range remote {
		if _, ok := local[p]; !ok {
			gone = append(gone, p)
		}
	}
	if len(send) == 0 && len(gone) == 0 {
		return before, nil
	}
	var buf bytes.Buffer
	skipped, err := mirror.WriteTar(&buf, e.Local, send, gone)
	if err != nil {
		return before, err
	}
	for _, p := range skipped {
		delete(local, p) // never reached the other side, so its absence there means nothing
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, trust.URL(addr)+"/mirror/in?ws="+ws, &buf)
	if err != nil {
		return before, err
	}
	resp, err := e.do(req)
	if err != nil {
		return before, err
	}
	resp.Body.Close()
	return before, nil
}

// untouched reports whether the local file at p is still the one that was
// copied out: same content as then, or absent then and now.
func (e *Envs) untouched(p string, before mirrored) bool {
	full, err := mirror.SafeJoin(e.Local, p)
	if err != nil {
		return false
	}
	was, had := before.files[p]
	info, err := os.Lstat(full)
	if err != nil {
		return os.IsNotExist(err) && !had
	}
	if at, ok := before.fresh[p]; ok && !at.Equal(info.ModTime()) {
		return false
	}
	return had && info.Mode().IsRegular() && info.Size() == was.Size && info.ModTime().Unix() == was.Mod
}

// holds reports whether the local file at p already is f.
func (e *Envs) holds(p string, f mirror.File) bool {
	full, err := mirror.SafeJoin(e.Local, p)
	if err != nil {
		return false
	}
	info, err := os.Lstat(full)
	return err == nil && info.Mode().IsRegular() && info.Size() == f.Size && info.ModTime().Unix() == f.Mod
}

// pullMirror brings back what a command changed in the other machine's copy:
// new and changed files, and files it removed. A file that also changed here
// meanwhile is kept, and so is everything when the copy itself is gone; the
// returned note says so.
func (e *Envs) pullMirror(ctx context.Context, addr, ws string, before mirrored) (string, error) {
	remote, err := e.mirrorManifest(ctx, addr, ws)
	if err != nil {
		return "", err
	}
	if len(remote) == 0 && len(before.files) > 0 {
		return "the project copy on that machine is empty now; nothing was removed here", nil
	}
	held := mirror.Drop(remote)
	var want, kept, tooBig, locked []string
	mayChange := func(p string) bool {
		full, err := mirror.SafeJoin(e.Local, p)
		if err != nil || e.allow(full, true) == nil {
			return true // a path that leaves the project is refused further on
		}
		locked = append(locked, p)
		return false
	}
	for p, f := range remote {
		if before.files[p] == f || e.holds(p, f) {
			continue
		}
		if !e.untouched(p, before) {
			kept = append(kept, p)
			continue
		}
		if mayChange(p) {
			want = append(want, p)
		}
	}
	for p := range before.files {
		if _, ok := remote[p]; ok {
			continue
		}
		if mirror.Covers(held, p) {
			tooBig = append(tooBig, p)
			continue
		}
		full, err := mirror.SafeJoin(e.Local, p)
		if err != nil {
			continue
		}
		if e.untouched(p, before) {
			if mayChange(p) {
				os.Remove(full)
			}
		} else if _, err := os.Lstat(full); err == nil {
			kept = append(kept, p)
		}
	}
	if len(want) > 0 {
		err = e.fetchMirror(ctx, addr, ws, want, func(p string) bool {
			ok := e.untouched(p, before)
			if !ok {
				kept = append(kept, p)
			}
			return ok
		})
	}
	var notes []string
	if len(kept) > 0 {
		notes = append(notes, "kept the version here, changed while the command ran: "+nameSome(kept))
	}
	if len(tooBig) > 0 {
		notes = append(notes, "not copied back, too large or unreadable there: "+nameSome(tooBig))
	}
	if len(locked) > 0 {
		notes = append(notes, "not copied back, this agent may not change them here: "+nameSome(locked))
	}
	return strings.Join(notes, "; "), err
}

// fetchMirror copies the named files from the other machine's copy to here.
func (e *Envs) fetchMirror(ctx context.Context, addr, ws string, files []string, accept func(string) bool) error {
	body, _ := json.Marshal(map[string]any{"ws": ws, "files": files})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, trust.URL(addr)+"/mirror/out", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = mirror.ReadTar(resp.Body, e.Local, accept)
	return err
}

// nameSome lists up to ten paths in order.
func nameSome(paths []string) string {
	slices.Sort(paths)
	if extra := len(paths) - 10; extra > 0 {
		return strings.Join(paths[:10], ", ") + fmt.Sprintf(" and %d more", extra)
	}
	return strings.Join(paths, ", ")
}

// mirrorTimeout bounds one copy each way.
const mirrorTimeout = 5 * time.Minute
