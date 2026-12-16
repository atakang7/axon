package axon

// env.go: environments. One daemon per machine (axon env) runs commands and
// hands out local files; the workspace itself is one folder that axon's
// machine shares over SMB and every daemon mounts. Nothing is synced.
//
//	axon (any machine) ── shares its folder over SMB
//	        │ HTTP :19336, bearer token
//	   ┌────┴────┐
//	daemon     daemon        mounts the share, runs exec there, serves fetch
//
// The daemon is the only moving part: it names itself, says what it has, and
// does what axon asks. Discovery is the same as the browser hub's: configured
// addresses first, then the machine's network neighbours.

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// EnvPort is the daemon's default port, next to the browser hub's 19335.
const EnvPort = 19336

// EnvStatus is what a daemon says about itself.
type EnvStatus struct {
	Name  string   `json:"name"`
	OS    string   `json:"os"`
	Arch  string   `json:"arch"`
	Has   []string `json:"has"`             // tools found on PATH: git, go, node, python, docker, nvidia-smi…
	Mount string   `json:"mount,omitempty"` // where the shared workspace is mounted, when it is
	Share string   `json:"share,omitempty"` // which share is mounted there
	Addr  string   `json:"addr,omitempty"`  // filled by the client: where it answered
}

// ---------------------------------------------------------------------------
// Daemon
// ---------------------------------------------------------------------------

// EnvDaemon serves one machine to axon.
type EnvDaemon struct {
	Name  string
	Token string // required on every request but /status
	Root  string // where shares are mounted; default ~/axon-share

	mu    sync.Mutex
	mount string
	share string
}

var envProbes = []string{"git", "go", "node", "python", "python3", "docker", "nvidia-smi", "rg"}

func (d *EnvDaemon) status() EnvStatus {
	var has []string
	for _, p := range envProbes {
		if _, err := exec.LookPath(p); err == nil {
			has = append(has, p)
		}
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		has = append(has, "desktop")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return EnvStatus{Name: d.Name, OS: runtime.GOOS, Arch: runtime.GOARCH, Has: has, Mount: d.mount, Share: d.share}
}

// Handler is the daemon's HTTP API.
func (d *EnvDaemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, d.status())
	})
	mux.HandleFunc("POST /exec", d.auth(d.handleExec))
	mux.HandleFunc("POST /fetch", d.auth(d.handleFetch))
	mux.HandleFunc("POST /mount", d.auth(d.handleMount))
	return mux
}

func (d *EnvDaemon) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if d.Token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(d.Token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h(w, r)
	}
}

type envExecReq struct {
	Command string `json:"command"`
	Dir     string `json:"dir,omitempty"` // relative to the mounted share; absolute is used as is
	Timeout int    `json:"timeout,omitempty"`
}

type envExecResp struct {
	Output string `json:"output"`
	Exit   int    `json:"exit"`
}

const envOutputCap = 64 << 10

func (d *EnvDaemon) handleExec(w http.ResponseWriter, r *http.Request) {
	var req envExecReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Command) == "" {
		http.Error(w, "need command", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	dir := d.mount
	d.mu.Unlock()
	if req.Dir != "" {
		if filepath.IsAbs(req.Dir) || dir == "" {
			dir = req.Dir
		} else {
			dir = filepath.Join(dir, req.Dir)
		}
	}
	timeout := 10 * time.Minute
	if req.Timeout > 0 {
		timeout = time.Duration(req.Timeout) * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	cmd := shellCommand(ctx, req.Command)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		code = ee.ExitCode()
	case err != nil:
		code = -1
		out.WriteString(err.Error())
	}
	text := out.String()
	if len(text) > envOutputCap {
		text = "[…cut]\n" + text[len(text)-envOutputCap:]
	}
	writeJSON(w, envExecResp{Output: text, Exit: code})
}

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", command)
	}
	return exec.CommandContext(ctx, "sh", "-c", command)
}

func (d *EnvDaemon) handleFetch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
		http.Error(w, "need path", http.StatusBadRequest)
		return
	}
	p := req.Path
	if strings.HasPrefix(p, "~") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[1:])
	}
	f, err := os.Open(p)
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
func (d *EnvDaemon) handleMount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Share string `json:"share"`
		User  string `json:"user,omitempty"`
		Pass  string `json:"pass,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !strings.HasPrefix(strings.ReplaceAll(req.Share, `\`, "/"), "//") {
		http.Error(w, "need share as //host/name", http.StatusBadRequest)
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

func (d *EnvDaemon) mountShare(ctx context.Context, share, user, pass string) (string, error) {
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
	root := d.Root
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

// ServeEnv runs the daemon until ctx ends. It refuses to listen beyond this
// machine without a token, because exec is the whole machine.
func ServeEnv(ctx context.Context, d *EnvDaemon, listen string) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if d.Token == "" && host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return errors.New("axon env: set AXON_ENVD_TOKEN to listen on the network")
	}
	srv := &http.Server{Addr: listen, Handler: d.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// ---------------------------------------------------------------------------
// Client
// ---------------------------------------------------------------------------

// Envs finds daemons and talks to them.
type Envs struct {
	Addrs []string // configured host:port, tried first
	Token string
	Share string // //host/name of this axon's workspace, mounted on demand
	User  string // SMB credentials for Share, when it needs them
	Pass  string
	Local string // this axon's workspace folder, where fetched files land

	http *http.Client
}

func (e *Envs) client() *http.Client {
	if e.http == nil {
		e.http = &http.Client{Timeout: 15 * time.Minute}
	}
	return e.http
}

// Discover returns every daemon that answers, configured ones first, then the
// network neighbours on EnvPort. Each is asked once, in parallel.
func (e *Envs) Discover(ctx context.Context) []EnvStatus {
	addrs := append([]string{}, e.Addrs...)
	addrs = append(addrs, net.JoinHostPort("127.0.0.1", fmt.Sprint(EnvPort)))
	for _, ip := range neighbourIPs(ctx) {
		addrs = append(addrs, net.JoinHostPort(ip, fmt.Sprint(EnvPort)))
	}

	var (
		mu    sync.Mutex
		found = map[string]EnvStatus{}
		order = map[string]int{}
		wg    sync.WaitGroup
	)
	probe := &http.Client{Timeout: 700 * time.Millisecond}
	for i, a := range dedupe(addrs) {
		wg.Add(1)
		go func(i int, addr string) {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/status", nil)
			resp, err := probe.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			var st EnvStatus
			if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&st) != nil || st.Name == "" {
				return
			}
			st.Addr = addr
			mu.Lock()
			if prev, ok := order[st.Name]; !ok || i < prev {
				found[st.Name], order[st.Name] = st, i
			}
			mu.Unlock()
		}(i, a)
	}
	wg.Wait()

	out := make([]EnvStatus, 0, len(found))
	for _, st := range found {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return order[out[i].Name] < order[out[j].Name] })
	return out
}

func (e *Envs) find(ctx context.Context, name string) (EnvStatus, error) {
	all := e.Discover(ctx)
	for _, st := range all {
		if st.Name == name {
			return st, nil
		}
	}
	names := make([]string, len(all))
	for i, st := range all {
		names[i] = st.Name
	}
	return EnvStatus{}, fmt.Errorf("no environment %q (found: %s)", name, strings.Join(names, ", "))
}

func (e *Envs) post(ctx context.Context, addr, path string, body any) (*http.Response, error) {
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+e.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, fmt.Errorf("%s %s: %s", addr, path, strings.TrimSpace(string(msg)))
	}
	return resp, nil
}

// Exec runs command on the named environment, inside the shared workspace
// when there is one. A daemon that has not mounted it yet is asked to first.
func (e *Envs) Exec(ctx context.Context, name, command, dir string, timeout int) (string, int, error) {
	st, err := e.find(ctx, name)
	if err != nil {
		return "", 0, err
	}
	if e.Share != "" && st.Share != e.Share {
		resp, err := e.post(ctx, st.Addr, "/mount", map[string]string{"share": e.Share, "user": e.User, "pass": e.Pass})
		if err != nil {
			return "", 0, err
		}
		resp.Body.Close()
	}
	resp, err := e.post(ctx, st.Addr, "/exec", envExecReq{Command: command, Dir: dir, Timeout: timeout})
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	var r envExecResp
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", 0, err
	}
	return r.Output, r.Exit, nil
}

// Fetch copies a file from the named environment's own disk into dest, a
// path inside this axon's workspace.
func (e *Envs) Fetch(ctx context.Context, name, path, dest string) (int64, error) {
	st, err := e.find(ctx, name)
	if err != nil {
		return 0, err
	}
	resp, err := e.post(ctx, st.Addr, "/fetch", map[string]string{"path": path})
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(e.Local, dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return 0, err
	}
	f, err := os.Create(dest)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// Tools are the agent's handles on the environments.
func (e *Envs) Tools() []Tool {
	return []Tool{
		{
			Name:        "env_list",
			Description: "List the machines (environments) axon can run commands on: name, OS, and what each has (git, go, node, python, docker, nvidia-smi, desktop).",
			Schema:      map[string]any{"type": "object"},
			Fn: func(ctx context.Context, _ json.RawMessage) (string, error) {
				all := e.Discover(ctx)
				if len(all) == 0 {
					return "no environments found (run `axon env` on a machine)", nil
				}
				var b strings.Builder
				for _, st := range all {
					fmt.Fprintf(&b, "%s  %s/%s  has: %s\n", st.Name, st.OS, st.Arch, strings.Join(st.Has, ","))
				}
				return b.String(), nil
			},
		},
		{
			Name:        "env_exec",
			Description: "Run a shell command on another machine. It runs inside the same shared workspace folder, so files written here are already there. Use it when this machine lacks what the command needs.",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env":     map[string]any{"type": "string", "description": "environment name from env_list"},
					"command": map[string]any{"type": "string"},
					"dir":     map[string]any{"type": "string", "description": "subfolder of the workspace (optional)"},
					"timeout": map[string]any{"type": "integer", "description": "seconds, default 600"},
				},
				"required": []string{"env", "command"},
			},
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				var a struct {
					Env, Command, Dir string
					Timeout           int
				}
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				out, code, err := e.Exec(ctx, a.Env, a.Command, a.Dir, a.Timeout)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("[%s exit %d]\n%s", a.Env, code, out), nil
			},
		},
		{
			Name:        "env_fetch",
			Description: "Copy a file from another machine's own disk (e.g. ~/Documents/spec.pdf on pc) into this workspace.",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env":  map[string]any{"type": "string"},
					"path": map[string]any{"type": "string", "description": "path on that machine; ~ is its home"},
					"dest": map[string]any{"type": "string", "description": "where to put it in the workspace"},
				},
				"required": []string{"env", "path", "dest"},
			},
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				var a struct{ Env, Path, Dest string }
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				n, err := e.Fetch(ctx, a.Env, a.Path, a.Dest)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("copied %d bytes from %s:%s to %s", n, a.Env, a.Path, a.Dest), nil
			},
		},
	}
}

// neighbourIPs lists the IPv4 addresses this machine has recently talked to,
// from the OS neighbour table. Nothing is scanned.
func neighbourIPs(ctx context.Context) []string {
	var out []byte
	if data, err := os.ReadFile("/proc/net/arp"); err == nil {
		out = data
	} else {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		out, _ = exec.CommandContext(ctx, "arp", "-a").Output()
	}
	seen := map[string]bool{}
	var ips []string
	for _, m := range regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`).FindAllString(string(out), -1) {
		ip := net.ParseIP(m).To4()
		if ip == nil || ip.IsMulticast() || ip[3] == 255 || ip[3] == 0 || seen[m] {
			continue
		}
		seen[m] = true
		ips = append(ips, m)
	}
	return ips
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// envsFromEnvironment turns on the env tools when AXON_ENVD_TOKEN is set.
// AXON_ENVS lists extra daemon addresses (host:port, comma separated);
// AXON_ENV_SHARE is this workspace's share (//host/name), with
// AXON_ENV_SHARE_USER / AXON_ENV_SHARE_PASS when it needs credentials.
func envsFromEnvironment(workdir string) *Envs {
	token := String("AXON_ENVD_TOKEN")
	if token == "" {
		return nil
	}
	var addrs []string
	for _, a := range strings.Split(String("AXON_ENVS"), ",") {
		if a = strings.TrimSpace(a); a != "" {
			if !strings.Contains(a, ":") {
				a = net.JoinHostPort(a, fmt.Sprint(EnvPort))
			}
			addrs = append(addrs, a)
		}
	}
	return &Envs{Addrs: addrs, Token: token, Share: String("AXON_ENV_SHARE"),
		User: String("AXON_ENV_SHARE_USER"), Pass: String("AXON_ENV_SHARE_PASS"), Local: workdir}
}
