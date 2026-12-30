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
}

// ScanTree lists the regular files under root by slash path.
func ScanTree(root string) (map[string]File, error) {
	out := map[string]File{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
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
		if err != nil || info.Size() > MaxFile {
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

// WriteTar streams files (and deletions) from root.
func WriteTar(w io.Writer, root string, files []string, deletions []string) error {
	tw := tar.NewWriter(w)
	if len(deletions) > 0 {
		body := []byte(strings.Join(deletions, "\n"))
		if err := tw.WriteHeader(&tar.Header{Name: Deletions, Mode: 0o644, Size: int64(len(body)), Format: tar.FormatPAX}); err != nil {
			return err
		}
		if _, err := tw.Write(body); err != nil {
			return err
		}
	}
	for _, rel := range files {
		full, err := SafeJoin(root, rel)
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

// ReadTar writes a tar stream's files under root, keeping their times, and
// applies its deletions.
func ReadTar(r io.Reader, root string) (int, error) {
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
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return n, err
		}
		mode := os.FileMode(hdr.Mode).Perm() | 0o600
		f, err := os.OpenFile(full, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return n, err
		}
		_, err = io.Copy(f, tr)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return n, err
		}
		os.Chtimes(full, hdr.ModTime, hdr.ModTime)
		n++
	}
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
