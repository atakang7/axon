// Package env implements Axon's environment daemon (`axon env` / `axon-node`):
// one HTTP server per machine that executes commands, mirrors workspaces,
// hosts the control plane, cycles, feedback router, dossier, and timers.
package env

import (
	"context"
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/env/control"
	"github.com/atakang7/axon/v2/env/cycle"
	"github.com/atakang7/axon/v2/env/feedback"
	"github.com/atakang7/axon/v2/env/mirror"
	"github.com/atakang7/axon/v2/env/node"
	"github.com/atakang7/axon/v2/env/roster"
	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/plug/tailscale"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice/desk"
	"github.com/atakang7/axon/v2/voice/persona"
)

// envSeenFor is how long a daemon that checked in stays listed.
const envSeenFor = 15 * time.Minute

// envCheckInEvery is how often a daemon checks in with the daemons it finds.
const envCheckInEvery = 3 * time.Minute

// Daemon serves one machine to axon.
type Daemon struct {
	Name     string
	Token    string // lets callers outside this machine and the tailnet in
	Folder   string // the folder this machine offers; commands run here by default
	MountDir string // where other machines' shares are mounted; default ~/axon-share
	// VoiceDir overrides where local Axon agent presence/inbox files live.
	VoiceDir string
	// PIDAlive, if set, drops cards of agents that ended without saying so.
	PIDAlive func(int) bool
	// Control exposes the native stateful /v1/agents and /v1/events control plane
	// when non-nil.
	Control control.ControlPlane
	// Cycles serves /v1/cycles, builder and verifier loops over Control, when
	// non-nil.
	Cycles *cycle.Engine
	// Feedback serves /v1/feedback, where results reach the user and the user's
	// words reach whoever made them, when non-nil.
	Feedback *feedback.Router
	// Preview serves /v1/preview, which leads to a result's page, when non-nil.
	Preview http.Handler
	// Dossier serves /v1/dossier, what axon voice knows about the user, when
	// non-nil.
	Dossier *persona.UserDossier
	// Timers serves /v1/timers, durable wall-clock timers kept by the daemon,
	// when non-nil.
	Timers http.Handler
	// Authenticator overrides the default auth chain (loopback + tailscale + bearer token).
	Authenticator node.Authenticator

	mu     sync.Mutex
	mount  string
	share  string
	seen   map[string]time.Time        // host:port of daemons that checked in
	agents map[string]roster.AgentCard // live agent telemetry registered with this daemon

	running atomic.Int64 // commands running now; an update restart waits for 0
}

// Busy reports how many commands are running, so a restart can wait them out.
func (d *Daemon) Busy() int64 { return d.running.Load() }

var envProbes = []string{"git", "go", "node", "python", "python3", "docker", "nvidia-smi", "rg"}

func (d *Daemon) status() axon.EnvStatus {
	var has []string
	for _, p := range envProbes {
		if _, err := exec.LookPath(p); err == nil {
			has = append(has, p)
		}
	}
	if desk.HasDesktop() {
		has = append(has, "desktop")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var seen []string
	for addr, at := range d.seen {
		if time.Since(at) < envSeenFor {
			seen = append(seen, addr)
		} else {
			delete(d.seen, addr)
		}
	}
	sort.Strings(seen)
	return axon.EnvStatus{Name: d.Name, OS: runtime.GOOS, Arch: runtime.GOARCH, Has: has, Folder: d.Folder, Mount: d.mount, Share: d.share, Seen: seen}
}

// noteCheckIn remembers a daemon that called /status with its port, so
// machines that cannot see it themselves learn of it from here. Loopback
// callers are left out: they are this machine.
func (d *Daemon) noteCheckIn(r *http.Request) {
	port, err := strconv.Atoi(r.Header.Get(axon.EnvCheckInHeader))
	if err != nil || port <= 0 || port > 65535 {
		return
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); err != nil || ip == nil || ip.IsLoopback() || r.Header.Get(axon.EnvCheckInName) == d.Name {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.seen == nil {
		d.seen = map[string]time.Time{}
	}
	d.seen[net.JoinHostPort(host, strconv.Itoa(port))] = time.Now()
}

// checkIn calls every daemon this machine can find, now and every few
// minutes, saying which port it listens on: they list it under seen, so a
// machine that cannot find this one (a pod sees no LAN neighbours) still can.
func (d *Daemon) checkIn(ctx context.Context, port int) {
	e := &axon.Envs{Token: d.Token, CheckInPort: port, CheckInName: d.Name}
	for {
		e.Discover(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(envCheckInEvery):
		}
	}
}

// Handler is the daemon's HTTP API.
func (d *Daemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		d.noteCheckIn(r)
		writeJSON(w, d.status())
	})
	mux.HandleFunc("POST /exec", d.auth(d.handleExec))
	mux.HandleFunc("POST /fetch", d.auth(d.handleFetch))
	mux.HandleFunc("POST /mount", d.auth(d.handleMount))
	mux.HandleFunc("POST /put", d.auth(d.handlePut))
	mux.HandleFunc("POST /mirror/manifest", d.auth(d.handleMirrorManifest))
	mux.HandleFunc("POST /mirror/in", d.auth(d.handleMirrorIn))
	mux.HandleFunc("POST /mirror/out", d.auth(d.handleMirrorOut))
	mux.HandleFunc("GET /agents", d.auth(d.handleAgentsList))
	mux.HandleFunc("POST /agents/register", d.auth(d.handleAgentRegister))
	mux.HandleFunc("POST /agents/spawn", d.auth(d.handleAgentSpawn))
	mux.HandleFunc("POST /agents/{id}/cmd", d.auth(d.handleAgentCmd))
	mux.HandleFunc("DELETE /agents/{id}", d.auth(d.handleAgentDelete))
	cp := d.Control
	if cp == nil {
		cp = control.NewManager(d.Name, nil)
		d.Control = cp
	}
	cpHandler := control.Handler(cp)
	if d.Cycles != nil {
		cycles := http.NewServeMux()
		d.Cycles.RegisterRoutes(cycles)
		mux.HandleFunc("/v1/cycles", d.auth(cycles.ServeHTTP))
		mux.HandleFunc("/v1/cycles/", d.auth(cycles.ServeHTTP))
	}
	if d.Feedback != nil {
		mux.HandleFunc("/v1/feedback", d.auth(d.Feedback.ServeHTTP))
		mux.HandleFunc("/v1/feedback/", d.auth(d.Feedback.ServeHTTP))
	}
	if d.Preview != nil {
		mux.HandleFunc("GET /v1/preview", d.auth(d.Preview.ServeHTTP))
	}
	mux.HandleFunc("GET /v1/projects", d.auth(d.handleProjects))
	if d.Dossier != nil {
		mux.HandleFunc("GET /v1/dossier", d.auth(d.handleDossier))
		mux.HandleFunc("PUT /v1/dossier", d.auth(d.handleDossierPut))
		mux.HandleFunc("DELETE /v1/dossier", d.auth(d.handleDossierDelete))
	}
	if d.Timers != nil {
		mux.HandleFunc("/v1/timers", d.auth(d.Timers.ServeHTTP))
	}
	mux.HandleFunc("/v1/", d.auth(func(w http.ResponseWriter, r *http.Request) {
		cpHandler.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /board", d.auth(func(w http.ResponseWriter, r *http.Request) {
		cpHandler.ServeHTTP(w, r)
	}))
	return mux
}

func (d *Daemon) authenticator() node.Authenticator {
	if d.Authenticator != nil {
		return d.Authenticator
	}
	return node.ChainAuth{
		node.TokenAuth{Token: d.Token, AllowLoopback: true},
		tailscale.Auth{AllowTailnetIP: true},
	}
}

// Trusted reports whether a request comes from this machine, the user's private
// network or a holder of the token, and not from another website.
func (d *Daemon) Trusted(r *http.Request) bool {
	_, err := d.authenticator().Authenticate(r)
	return err == nil && sameSite(r)
}

func (d *Daemon) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := d.authenticator().Authenticate(r); err == nil {
			if !sameSite(r) {
				http.Error(w, "axon env: refused a request made by another website", http.StatusForbidden)
				return
			}
			h(w, r)
			return
		}
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		msg := fmt.Sprintf("axon env %q: refused %s: only this machine and the tailnet (100.64.0.0/10) are trusted", d.Name, host)
		if d.Token != "" {
			msg += "; the token sent does not match AXON_ENVD_TOKEN"
		} else {
			msg += "; set AXON_ENVD_TOKEN on both sides to let it in"
		}
		http.Error(w, msg, http.StatusForbidden)
	}
}

func trustedPeer(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || tailscale.IsTailnetIP(ip))
}

const envOutputCap = 64 << 10

func (d *Daemon) handleExec(w http.ResponseWriter, r *http.Request) {
	d.running.Add(1)
	defer d.running.Add(-1)
	var req axon.EnvExecReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Command) == "" {
		http.Error(w, "need command", http.StatusBadRequest)
		return
	}
	dir := d.workFolder()
	if req.Workspace != "" {
		root, err := mirror.Root(req.Workspace)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		os.MkdirAll(root, 0o755)
		dir = root
	}
	if req.Dir != "" {
		if filepath.IsAbs(req.Dir) || dir == "" {
			dir = req.Dir
		} else {
			dir = filepath.Join(dir, req.Dir)
		}
	}
	// A command runs until it ends or its caller goes away, unless the
	// caller asked for a limit.
	ctx, cancel := context.WithCancel(r.Context())
	if req.Timeout > 0 {
		ctx, cancel = context.WithTimeout(r.Context(), time.Duration(req.Timeout)*time.Second)
	}
	defer cancel()

	cmd := shellCommand(ctx, req.Command)
	cmd.Dir = dir
	out := node.NewBoundedBuffer(envOutputCap)
	cmd.Stdout, cmd.Stderr = out, out
	// The command runs as one process group, so a stop or timeout ends the
	// programs it started too (a render left behind keeps the GPU busy).
	cmd.Cancel = func() error { return nil }
	cmd.WaitDelay = 0
	group, err := proctree.StartManaged(cmd)
	if err == nil {
		stop := context.AfterFunc(ctx, func() { _ = group.Terminate(true) })
		err = cmd.Wait()
		stop()
		group.Close()
	}
	code := 0
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		code = ee.ExitCode()
	case err != nil:
		code = -1
		_, _ = out.Write([]byte(err.Error()))
	}
	text := out.String()
	if out.Truncated() {
		text = "[…cut]\n" + text
	}
	writeJSON(w, axon.EnvExecResp{Output: text, Exit: code})
}

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", command)
	}
	return exec.CommandContext(ctx, "sh", "-c", command)
}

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

// installDevTools installs the common dev tools this machine is missing
// (git, node, python, go, rg) with its package manager, once, on start.
func (d *Daemon) installDevTools(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	for _, t := range [][4]string{ // bin, winget, apt, brew
		{"git", "Git.Git", "git", "git"},
		{"node", "OpenJS.NodeJS.LTS", "nodejs npm", "node"},
		{"python", "Python.Python.3.12", "python3 python-is-python3", "python"},
		{"go", "GoLang.Go", "golang", "go"},
		{"rg", "BurntSushi.ripgrep.MSVC", "ripgrep", "ripgrep"},
		{"bash", "Git.Git", "bash", "bash"},                             // for agents that call bash
		{"chrome", "Google.Chrome", "chromium", "--cask google-chrome"}, // screenshot tool
	} {
		if haveTool(t[0]) {
			continue
		}
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "windows":
			cmd = exec.CommandContext(ctx, "winget", "install", "-e", "--id", t[1], "--silent", "--accept-package-agreements", "--accept-source-agreements")
		case "darwin":
			cmd = exec.CommandContext(ctx, "sh", "-c", "brew install "+t[3])
		default:
			cmd = exec.CommandContext(ctx, "sh", "-c", "sudo -n apt-get install -y "+t[2]+" || apt-get install -y "+t[2])
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "axon env: install %s failed: %v %s\n", t[0], err, strings.TrimSpace(string(out)))
		} else {
			fmt.Fprintf(os.Stderr, "axon env: installed %s\n", t[0])
		}
	}
}

// haveTool reports whether bin is installed. Chrome is rarely on PATH, so it
// is also looked for where its installers put it.
func haveTool(bin string) bool {
	if bin != "chrome" {
		_, err := exec.LookPath(bin)
		return err == nil
	}
	for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"} {
		if _, err := exec.LookPath(n); err == nil {
			return true
		}
	}
	for _, p := range []string{
		os.Getenv("ProgramFiles") + `\Google\Chrome\Application\chrome.exe`,
		os.Getenv("ProgramFiles(x86)") + `\Google\Chrome\Application\chrome.exe`,
		os.Getenv("LOCALAPPDATA") + `\Google\Chrome\Application\chrome.exe`,
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// Serve runs the daemon until ctx ends. Exec is the whole machine, so
// every request but /status passes auth.
func Serve(ctx context.Context, d *Daemon, listen string) error {
	if d.Name == "" {
		return errors.New("axon env: no name; pass -name or set AXON_ENV_NAME")
	}
	if d.Folder != "" {
		if st, err := os.Stat(d.Folder); err != nil || !st.IsDir() {
			return fmt.Errorf("axon env: folder %q is not a directory; pass -folder or set AXON_ENV_FOLDER", d.Folder)
		}
	}
	if !strings.EqualFold(os.Getenv("AXON_ENV_INSTALL"), "off") {
		go d.installDevTools(ctx)
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		if isAddrInUse(err) {
			return fmt.Errorf("axon env: %s is taken; is another daemon already running here? (`curl http://%s/status`)", listen, strings.Replace(listen, "0.0.0.0", "127.0.0.1", 1))
		}
		return fmt.Errorf("axon env: listen %s: %w", listen, err)
	}
	srv := &http.Server{Handler: d.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	go d.checkIn(ctx, ln.Addr().(*net.TCPAddr).Port)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func isAddrInUse(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "listen" && strings.Contains(strings.ToLower(err.Error()), "address already in use") ||
		strings.Contains(err.Error(), "Only one usage of each socket address")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
