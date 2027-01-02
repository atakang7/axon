// Package mirror streams project folder changes between an axon client and a
// remote environment daemon as tar archives.
package mirror

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/atakang7/axon/v2/daemon/internal/atomicfile"
)

const MaxFile = 64 << 20

// Deletions is a tar entry that lists paths to remove, one per line.
const Deletions = ".axon-mirror-delete"

var SkipDirs = map[string]bool{
	"node_modules": true, ".venv": true, "venv": true, "__pycache__": true,
	".next": true, ".gradle": true, ".terraform": true, ".cache": true,
}

// File records a mirrored file's size and modification time.
type File struct {
	Size int64 `json:"size"`
	Mod  int64 `json:"mod"` // unix seconds

	// Held marks a path that exists but is not copied: a file over MaxFile, or
	// something the scan could not read. Without the mark it would look
	// deleted to the other side.
	Held bool `json:"held,omitempty"`
}

// Drop removes the held paths from files and returns them.
func Drop(files map[string]File) (held map[string]File) {
	held = map[string]File{}
	for p, f := range files {
		if f.Held {
			held[p] = f
			delete(files, p)
		}
	}
	return held
}

// Covers reports whether p is one of the held paths or lies under one.
func Covers(held map[string]File, p string) bool {
	for ; p != "." && p != "/"; p = path.Dir(p) {
		if _, ok := held[p]; ok {
			return true
		}
	}
	return false
}

// ScanTree lists the regular files under root by slash path. A path that
// exists but cannot be copied is listed as Held.
func ScanTree(root string) (map[string]File, error) {
	out := map[string]File{}
	hold := func(p string, f File) {
		if rel, err := filepath.Rel(root, p); err == nil {
			f.Held = true
			out[filepath.ToSlash(rel)] = f
		}
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			if !errors.Is(err, fs.ErrNotExist) {
				hold(p, File{})
			}
			return nil
		}
		if d.IsDir() {
			if p != root && SkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || d.Name() == Deletions {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				hold(p, File{})
			}
			return nil
		}
		if info.Size() > MaxFile {
			hold(p, File{Size: info.Size(), Mod: info.ModTime().Unix()})
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		out[filepath.ToSlash(rel)] = File{Size: info.Size(), Mod: info.ModTime().Unix()}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	return out, err
}

// SafeJoin resolves a slash path from the other side inside root, or fails.
func SafeJoin(root, rel string) (string, error) {
	clean := path.Clean("/" + rel)[1:]
	if clean == "" || clean != rel || strings.Contains(rel, "\\") || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("bad path %q", rel)
	}
	return filepath.Join(root, filepath.FromSlash(clean)), nil
}

// WriteTar streams files (and deletions) from root. It returns the files it
// left out because they were gone or could not be opened.
func WriteTar(w io.Writer, root string, files []string, deletions []string) (skipped []string, err error) {
	tw := tar.NewWriter(w)
	if len(deletions) > 0 {
		body := []byte(strings.Join(deletions, "\n"))
		if err := tw.WriteHeader(&tar.Header{Name: Deletions, Mode: 0o644, Size: int64(len(body)), Format: tar.FormatPAX}); err != nil {
			return skipped, err
		}
		if _, err := tw.Write(body); err != nil {
			return skipped, err
		}
	}
	for _, rel := range files {
		full, err := SafeJoin(root, rel)
		if err != nil {
			return skipped, err
		}
		f, err := os.Open(full)
		if err != nil {
			skipped = append(skipped, rel)
			continue
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			skipped = append(skipped, rel)
			continue
		}
		hdr := &tar.Header{Name: rel, Mode: int64(info.Mode().Perm()), Size: info.Size(), ModTime: info.ModTime(), Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			f.Close()
			return skipped, err
		}
		_, err = io.CopyN(tw, f, info.Size())
		f.Close()
		if err != nil {
			return skipped, err
		}
	}
	return skipped, tw.Close()
}

// ReadTar writes a tar stream's files under root, keeping their times, and
// applies its deletions. A file is replaced whole or not at all. accept, when
// set, is asked right before each file is replaced and may refuse it.
func ReadTar(r io.Reader, root string, accept func(rel string) bool) (int, error) {
	tr := tar.NewReader(r)
	n := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		if hdr.Name == Deletions {
			body, err := io.ReadAll(io.LimitReader(tr, 16<<20))
			if err != nil {
				return n, err
			}
			for _, rel := range strings.Split(string(body), "\n") {
				if full, err := SafeJoin(root, rel); err == nil {
					os.Remove(full)
				}
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		full, err := SafeJoin(root, hdr.Name)
		if err != nil {
			return n, err
		}
		wrote, err := receive(tr, full, hdr, func() bool { return accept == nil || accept(hdr.Name) })
		if err != nil {
			return n, err
		}
		if wrote {
			n++
		}
	}
}

// receive puts one tar entry at full through a temporary file beside it, so a
// broken stream never leaves half a file. It reports whether it wrote.
func receive(r io.Reader, full string, hdr *tar.Header, accept func() bool) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return false, err
	}
	tmp := fmt.Sprintf("%s.axon-%d.tmp", full, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode).Perm()|0o600)
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp) // a no-op once the file is in place
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	if !accept() {
		return false, nil
	}
	if old, err := os.Stat(full); err == nil {
		os.Chmod(tmp, old.Mode().Perm()) // a file that was here keeps its own mode
	}
	os.Chtimes(tmp, hdr.ModTime, hdr.ModTime)
	return true, atomicfile.Replace(tmp, full)
}

var mirrorID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,120}$`)

// Root is where a workspace's copy lives on this machine.
func Root(ws string) (string, error) {
	if !mirrorID.MatchString(ws) || strings.Contains(ws, "..") {
		return "", fmt.Errorf("bad workspace %q", ws)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".axon", "mirror", ws), nil
}

// WorkspaceID names this axon's project folder on other machines: readable,
// and unique per machine and path.
func WorkspaceID(local string) string {
	abs, _ := filepath.Abs(local)
	host, _ := os.Hostname()
	sum := sha256.Sum256([]byte(strings.ToLower(host + "|" + abs)))
	name := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(filepath.Base(abs), "_")
	if len(name) > 60 {
		name = name[:60]
	}
	return name + "-" + hex.EncodeToString(sum[:])[:12]
}
