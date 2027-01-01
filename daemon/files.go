package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// envPutMaxBytes bounds a single /put upload so one caller cannot fill disk.
const envPutMaxBytes = 256 << 20

// workFolder is where commands run and short paths start.
func (d *Daemon) workFolder() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mount != "" {
		return d.mount
	}
	return d.Folder
}

// resolve turns a path from a caller into one on this machine's disk.
func (d *Daemon) resolve(p string) string {
	if strings.HasPrefix(p, "~") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(d.workFolder(), p)
}

// handlePut writes the request body to ?path on this machine. A relative
// path lands in the folder commands run in, so a command finds it there.
func (d *Daemon) handlePut(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		http.Error(w, "need path", http.StatusBadRequest)
		return
	}
	if !d.may(w, r, canExec, outside, "write "+p) {
		return
	}
	p = d.resolve(p)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	f, err := os.Create(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	body := http.MaxBytesReader(w, r.Body, envPutMaxBytes)
	n, err := io.Copy(f, body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"path": p, "bytes": n})
}

func (d *Daemon) handleFetch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
		http.Error(w, "need path", http.StatusBadRequest)
		return
	}
	if !d.may(w, r, canExec, outside, "read "+req.Path) {
		return
	}
	f, err := os.Open(d.resolve(req.Path))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.IsDir() {
		http.Error(w, "not a file", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	io.Copy(w, f)
}

// handleMount mounts an SMB share (//host/name) with the OS's own client.
func (d *Daemon) handleMount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Share string `json:"share"`
		User  string `json:"user,omitempty"`
		Pass  string `json:"pass,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !strings.HasPrefix(strings.ReplaceAll(req.Share, `\`, "/"), "//") {
		http.Error(w, "need share as //host/name", http.StatusBadRequest)
		return
	}
	if !d.may(w, r, canExec, outside, "use the shared drive "+req.Share) {
		return
	}
	d.mu.Lock()
	same := d.share == req.Share && d.mount != ""
	d.mu.Unlock()
	if !same {
		mount, err := d.mountShare(r.Context(), req.Share, req.User, req.Pass)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		d.mu.Lock()
		d.mount, d.share = mount, req.Share
		d.mu.Unlock()
	}
	writeJSON(w, d.status())
}

func (d *Daemon) mountShare(ctx context.Context, share, user, pass string) (string, error) {
	unix := strings.ReplaceAll(share, `\`, "/")
	if runtime.GOOS == "windows" {
		// Windows opens \\host\name directly: no mount, the UNC path is the folder.
		unc := strings.ReplaceAll(unix, "/", `\`)
		args := []string{"use", unc}
		if user != "" {
			args = append(args, "/user:"+user, pass)
		}
		out, err := exec.CommandContext(ctx, "net", args...).CombinedOutput()
		if err != nil && !strings.Contains(string(out), "1219") { // 1219: already connected
			return "", fmt.Errorf("net use: %s", strings.TrimSpace(string(out)))
		}
		return unc, nil
	}
	root := d.MountDir
	if root == "" {
		home, _ := os.UserHomeDir()
		root = filepath.Join(home, "axon-share")
	}
	target := filepath.Join(root, regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(strings.TrimPrefix(unix, "//"), "_"))
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", err
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		src := unix
		if user != "" {
			src = "//" + user + ":" + pass + "@" + strings.TrimPrefix(unix, "//")
		}
		cmd = exec.CommandContext(ctx, "mount_smbfs", src, target)
	} else {
		opts := "guest"
		if user != "" {
			opts = "username=" + user + ",password=" + pass
		}
		cmd = exec.CommandContext(ctx, "mount", "-t", "cifs", unix, target, "-o", opts+",uid="+fmt.Sprint(os.Getuid()))
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s: %s", cmd.Path, strings.TrimSpace(string(out)))
	}
	return target, nil
}
