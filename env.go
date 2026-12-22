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
// The daemon belongs to the machine, not to axon: the environment starts it
// (a login item on a PC, a container in a pod) and any number of axons use
// it. Axon never starts one; with none around it runs its tools locally.
//
// Trust: requests from this machine and from the user's private network
// are served; anyone else needs AXON_ENVD_TOKEN.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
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

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/node"
	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/private"
)

// EnvPort is the daemon's default port, next to the browser hub's 19335.
const EnvPort = 19336

// LocalEnvAddr is where this machine's daemon answers: AXON_ENV_LISTEN, the
// address the daemon was told to listen on, or the default port.
func LocalEnvAddr() string {
	host, port, err := net.SplitHostPort(String("AXON_ENV_LISTEN"))
	if err != nil || port == "" {
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(EnvPort))
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// EnvStatus is what a daemon says about itself.
type EnvStatus struct {
	Name   string   `json:"name"`
	OS     string   `json:"os"`
	Arch   string   `json:"arch"`
	Has    []string `json:"has"`              // tools found on PATH: git, go, node, python, docker, nvidia-smi…
	Folder string   `json:"folder,omitempty"` // the folder this machine offers; commands run here by default
	Mount  string   `json:"mount,omitempty"`  // where another machine's shared workspace is mounted, when it is
	Share  string   `json:"share,omitempty"`  // which share is mounted there
	Addr   string   `json:"addr,omitempty"`   // filled by the client: where it answered
	Seen   []string `json:"seen,omitempty"`   // other daemons that checked in lately, host:port
	Proof  string   `json:"proof,omitempty"`  // that it knows the token; see env_known.go

	known bool
}

// envCheckInHeader marks a /status call from another daemon; its value is the
// port that daemon listens on, so the one called can list it under seen.
const envCheckInHeader = "X-Axon-Env-Port"

// envCheckInName carries the caller's name, so a daemon reaching itself
// through one of its own addresses does not list itself.
const envCheckInName = "X-Axon-Env-Name"

// envSeenFor is how long a daemon that checked in stays listed.
const envSeenFor = 15 * time.Minute

// envCheckInEvery is how often a daemon checks in with the daemons it finds.
const envCheckInEvery = 3 * time.Minute

// ---------------------------------------------------------------------------
// Daemon
// ---------------------------------------------------------------------------

// EnvDaemon serves one machine to axon.
type EnvDaemon struct {
	Name     string
	Token    string // lets callers outside this machine and the private network in
	Folder   string // the folder this machine offers; commands run here by default
	MountDir string // where other machines' shares are mounted; default ~/axon-share
	// Control exposes the native stateful /v1/agents and /v1/events control plane
	// when non-nil.
	Control control.ControlPlane
	// Phone serves /phone, the one address that brings a phone to Axon.
	Phone http.Handler
	// Feedback serves /v1/feedback, where results reach the user and the user's
	// words reach whoever made them, when non-nil.
	Feedback *feedback.Router
	// Preview serves /v1/preview, which leads to a result's page, when non-nil.
	Preview http.Handler
	// Together serves /v1/together, what the user's own machines share, when
	// non-nil.
	Together http.Handler
	// Reach serves /v1/reach, which does something at this machine, or at another
	// of the user's for this one, when non-nil.
	Reach http.Handler
	// Hand serves /v1/hand, what the user last had in front of them here, and
	// /v1/hand/here, whether they are here now, when non-nil.
	Hand http.Handler
	// Dossier serves /v1/dossier, what axon voice knows about the user, when
	// non-nil.
	Dossier *persona.UserDossier
	// Authenticator overrides the default auth chain (loopback + private network + bearer token).
	Authenticator node.Authenticator

	mu    sync.Mutex
	mount string
	share string
	seen  map[string]time.Time // host:port of daemons that checked in

	running atomic.Int64 // commands running now; an update restart waits for 0
}

// Busy reports how many commands are running, so a restart can wait them out.
func (d *EnvDaemon) Busy() int64 { return d.running.Load() }

var envProbes = []string{"git", "go", "node", "python", "python3", "docker", "nvidia-smi", "rg"}

func (d *EnvDaemon) status() EnvStatus {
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
	return EnvStatus{Name: d.Name, OS: runtime.GOOS, Arch: runtime.GOARCH, Has: has, Folder: d.Folder, Mount: d.mount, Share: d.share, Seen: seen}
}

// noteCheckIn remembers a daemon that called /status with its port, so
// machines that cannot see it themselves learn of it from here. Loopback
// callers are left out: they are this machine.
func (d *EnvDaemon) noteCheckIn(r *http.Request) {
	port, err := strconv.Atoi(r.Header.Get(envCheckInHeader))
	if err != nil || port <= 0 || port > 65535 {
		return
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); err != nil || ip == nil || ip.IsLoopback() || r.Header.Get(envCheckInName) == d.Name {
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
func (d *EnvDaemon) checkIn(ctx context.Context, port int) {
	e := &Envs{Token: d.Token, checkInPort: port, checkInName: d.Name}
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
func (d *EnvDaemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		d.noteCheckIn(r)
		st := d.status()
		st.Proof = d.prove(r)
		writeJSON(w, st)
	})
	mux.HandleFunc("POST /exec", d.auth(d.handleExec))
	mux.HandleFunc("POST /fetch", d.auth(d.handleFetch))
	mux.HandleFunc("POST /mount", d.auth(d.handleMount))
	mux.HandleFunc("POST /put", d.auth(d.handlePut))
	mux.HandleFunc("POST /mirror/manifest", d.auth(d.handleMirrorManifest))
	mux.HandleFunc("POST /mirror/in", d.auth(d.handleMirrorIn))
	mux.HandleFunc("POST /mirror/out", d.auth(d.handleMirrorOut))
	cp := d.Control
	if cp == nil {
		cp = control.NewManager(d.Name, nil)
		d.Control = cp
	}
	cpHandler := control.Handler(cp)
	if d.Feedback != nil {
		mux.HandleFunc("/v1/feedback", d.auth(d.Feedback.ServeHTTP))
		mux.HandleFunc("/v1/feedback/", d.auth(d.Feedback.ServeHTTP))
	}
	if d.Together != nil {
		mux.HandleFunc("GET /v1/together", d.auth(d.Together.ServeHTTP))
	}
	if d.Hand != nil {
		mux.HandleFunc("GET /v1/hand", d.auth(d.Hand.ServeHTTP))
		mux.HandleFunc("GET /v1/hand/here", d.auth(d.Hand.ServeHTTP))
	}
	if d.Reach != nil {
		mux.HandleFunc("POST /v1/reach", d.auth(d.Reach.ServeHTTP))
	}
	if d.Preview != nil {
		mux.HandleFunc("GET /v1/preview", d.auth(d.Preview.ServeHTTP))
	}
	mux.HandleFunc("GET /v1/projects", d.auth(d.handleProjects))
	mux.HandleFunc("POST /v1/projects", d.auth(d.handleProjectNew))
	if d.Dossier != nil {
		mux.HandleFunc("GET /v1/dossier", d.auth(d.handleDossier))
		mux.HandleFunc("PUT /v1/dossier", d.auth(d.handleDossierPut))
		mux.HandleFunc("DELETE /v1/dossier", d.auth(d.handleDossierDelete))
	}
	mux.HandleFunc("/v1/", d.auth(func(w http.ResponseWriter, r *http.Request) {
		cpHandler.ServeHTTP(w, r)
	}))
	if d.Phone != nil {
		mux.HandleFunc("GET /phone", d.auth(d.Phone.ServeHTTP))
		mux.HandleFunc("/phone/", d.auth(d.Phone.ServeHTTP))
	}
	mux.HandleFunc("GET /board", d.auth(func(w http.ResponseWriter, r *http.Request) {
		cpHandler.ServeHTTP(w, r)
	}))
	return mux
}

func (d *EnvDaemon) authenticator() node.Authenticator {
	if d.Authenticator != nil {
		return d.Authenticator
	}
	return node.ChainAuth{
		node.TokenAuth{Token: d.Token, AllowLoopback: true},
		private.Net,
	}
}

// Trusted reports whether a request comes from this machine, the user's private
// network or a holder of the token, and not from another website.
func (d *EnvDaemon) Trusted(r *http.Request) bool {
	_, err := d.authenticator().Authenticate(r)
	return err == nil && sameSite(r)
}

func (d *EnvDaemon) auth(h http.HandlerFunc) http.HandlerFunc {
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
		msg := fmt.Sprintf("axon env %q: refused %s: only this machine and your private network are trusted", d.Name, host)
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
	return ip != nil && (ip.IsLoopback() || private.Net.Has(ip))
}

type envExecReq struct {
	Command string `json:"command"`
	Dir     string `json:"dir,omitempty"` // relative to the mounted share; absolute is used as is
	Timeout int    `json:"timeout,omitempty"`
	// Workspace runs the command in that project's copy on this machine.
	Workspace string `json:"workspace,omitempty"`
}

type envExecResp struct {
	Output string `json:"output"`
	Exit   int    `json:"exit"`
}

const envOutputCap = 64 << 10

func (d *EnvDaemon) handleExec(w http.ResponseWriter, r *http.Request) {
	d.running.Add(1)
	defer d.running.Add(-1)
	var req envExecReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Command) == "" {
		http.Error(w, "need command", http.StatusBadRequest)
		return
	}
	dir := d.workFolder()
	if req.Workspace != "" {
		root, err := mirrorRoot(req.Workspace)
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
	group, err := startManagedProcess(cmd)
	if err == nil {
		stop := context.AfterFunc(ctx, func() { group.terminate(true) })
		err = cmd.Wait()
		stop()
		group.close()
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
	writeJSON(w, envExecResp{Output: text, Exit: code})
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
func (d *EnvDaemon) workFolder() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mount != "" {
		return d.mount
	}
	return d.Folder
}

// resolve turns a path from a caller into one on this machine's disk.
func (d *EnvDaemon) resolve(p string) string {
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
func (d *EnvDaemon) handlePut(w http.ResponseWriter, r *http.Request) {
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

func (d *EnvDaemon) handleFetch(w http.ResponseWriter, r *http.Request) {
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
func (d *EnvDaemon) installDevTools(ctx context.Context) {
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

// ListenEnv takes the daemon's address. Whoever holds it is the one daemon
// here, so take it before touching anything a running one has saved.
func ListenEnv(listen string) (net.Listener, error) {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		if isAddrInUse(err) {
			return nil, fmt.Errorf("axon env: %s is taken; is another daemon already running here? (`curl http://%s/status`)", listen, strings.Replace(listen, "0.0.0.0", "127.0.0.1", 1))
		}
		return nil, fmt.Errorf("axon env: listen %s: %w", listen, err)
	}
	return ln, nil
}

// ServeEnv takes the address and runs the daemon there until ctx ends.
func ServeEnv(ctx context.Context, d *EnvDaemon, listen string) error {
	ln, err := ListenEnv(listen)
	if err != nil {
		return err
	}
	return d.Serve(ctx, ln)
}

// Serve runs the daemon on ln until ctx ends. Exec is the whole machine, so
// every request but /status passes auth.
func (d *EnvDaemon) Serve(ctx context.Context, ln net.Listener) error {
	defer ln.Close()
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

	checkInPort int    // set by a daemon: sent with /status so the one called lists it under seen
	checkInName string // and its name, so it is not listed by itself
	http        *http.Client
	jobs        envJobs

	foundMu sync.Mutex
	found   []EnvStatus // last Discover, reused by find for envFoundFor
	foundAt time.Time
}

func (e *Envs) client() *http.Client {
	if e.http == nil {
		e.http = &http.Client{} // a long command may run for hours
	}
	return e.http
}

// Discover returns every daemon that answers: this machine's first, then the
// configured ones, then the network neighbours on EnvPort. A machine reached
// at several addresses is listed once, under the earliest.
//
// Daemons list the daemons that checked in with them under seen; those are
// probed too, one hop, so a machine that cannot see another on its own
// network (a pod) still finds it through a daemon that can.
func (e *Envs) Discover(ctx context.Context) []EnvStatus {
	addrs := []string{LocalEnvAddr()}
	addrs = append(addrs, e.Addrs...)
	for _, ip := range neighbourIPs(ctx) {
		addrs = append(addrs, net.JoinHostPort(ip, fmt.Sprint(EnvPort)))
	}
	found := e.probe(ctx, addrs)
	asked := map[string]bool{}
	for _, a := range addrs {
		asked[a] = true
	}
	var more []string
	for _, st := range found {
		for _, a := range st.Seen {
			if !asked[a] {
				asked[a] = true
				more = append(more, a)
			}
		}
	}
	if len(more) == 0 {
		return found
	}
	return e.probe(ctx, append(addrs, more...))
}

// probe asks each address for /status once, in parallel, and keeps the
// daemons that answer, in address order.
func (e *Envs) probe(ctx context.Context, addrs []string) []EnvStatus {
	return e.probeWithin(ctx, 700*time.Millisecond, addrs)
}

// probeWithin is probe with its own time for an address to accept.
func (e *Envs) probeWithin(ctx context.Context, accept time.Duration, addrs []string) []EnvStatus {
	var (
		mu    sync.Mutex
		found = map[string]EnvStatus{}
		order = map[string]int{}
		wg    sync.WaitGroup
	)
	// An address with nobody there is given up on quickly. One that accepted
	// the connection is a machine that may only be busy, so it gets longer.
	transport := &http.Transport{DialContext: (&net.Dialer{Timeout: accept}).DialContext, DisableKeepAlives: true}
	probe := &http.Client{Transport: transport, Timeout: 4 * time.Second}
	for i, a := range dedupe(addrs) {
		wg.Add(1)
		go func(i int, addr string) {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/status", nil)
			if e.checkInPort > 0 {
				req.Header.Set(envCheckInHeader, strconv.Itoa(e.checkInPort))
				req.Header.Set(envCheckInName, e.checkInName)
			}
			ask := e.ask(addr)
			if ask != "" {
				req.Header.Set(envAskHeader, ask)
			}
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
			st.check(e, ask)
			mu.Lock()
			// A stranger cannot take the name of a machine that is known.
			prev, ok := order[st.Name]
			if was := found[st.Name].known; !ok || (st.known && !was) || (st.known == was && i < prev) {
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

// envFoundFor is how long find trusts the last Discover. Probing the
// network costs most of a second; doing it on every command adds up.
const envFoundFor = time.Minute

func (e *Envs) find(ctx context.Context, name string) (EnvStatus, error) {
	e.foundMu.Lock()
	recent, at := e.found, e.foundAt
	e.foundMu.Unlock()
	if time.Since(at) < envFoundFor {
		for _, st := range recent {
			if st.Name == name && st.known {
				return st, nil
			}
		}
	}
	all := e.Discover(ctx)
	e.foundMu.Lock()
	e.found, e.foundAt = all, time.Now()
	e.foundMu.Unlock()
	for _, st := range all {
		if st.Name == name && st.known {
			return st, nil
		}
		if st.Name == name {
			return EnvStatus{}, fmt.Errorf("environment %q at %s did not show that it is yours: set the same AXON_ENVD_TOKEN on both machines (and update axon there), or name %s in AXON_ENVS", name, st.Addr, st.Addr)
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
	// No share: the project folder is copied there and back around the command.
	ws := ""
	var before map[string]mirrorFile
	if e.Share == "" && e.Local != "" {
		ws = workspaceID(e.Local)
		pctx, cancel := context.WithTimeout(ctx, mirrorTimeout)
		before, err = e.pushMirror(pctx, st.Addr, ws)
		cancel()
		if err != nil {
			return "", 0, fmt.Errorf("copying the project to %s: %w", name, err)
		}
	}
	resp, err := e.post(ctx, st.Addr, "/exec", envExecReq{Command: command, Dir: dir, Timeout: timeout, Workspace: ws})
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	var r envExecResp
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", 0, err
	}
	if ws != "" {
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mirrorTimeout)
		err := e.pullMirror(pctx, st.Addr, ws, before)
		cancel()
		if err != nil {
			r.Output += "\n[axon: copying results back failed: " + err.Error() + "]"
		}
	}
	return r.Output, r.Exit, nil
}

// Put copies src, a file in this axon's workspace, to path on the named
// environment; a relative path lands where its commands run. It returns the
// full path written there.
func (e *Envs) Put(ctx context.Context, name, src, path string) (string, int64, error) {
	st, err := e.find(ctx, name)
	if err != nil {
		return "", 0, err
	}
	if !filepath.IsAbs(src) {
		src = filepath.Join(e.Local, src)
	}
	f, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+st.Addr+"/put?path="+url.QueryEscape(path), f)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Authorization", "Bearer "+e.Token)
	resp, err := e.client().Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", 0, fmt.Errorf("%s /put: %s", st.Addr, strings.TrimSpace(string(msg)))
	}
	var r struct {
		Path  string `json:"path"`
		Bytes int64  `json:"bytes"`
	}
	err = json.NewDecoder(resp.Body).Decode(&r)
	return r.Path, r.Bytes, err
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
			Description: "env_list() → other machines' daemons: name, OS, tools, command folder, shared mount",
			Schema:      map[string]any{"type": "object"},
			Fn: func(ctx context.Context, _ json.RawMessage) (string, error) {
				all := e.Discover(ctx)
				if len(all) == 0 {
					return "no environments found (run `axon env` on a machine)", nil
				}
				var b strings.Builder
				for _, st := range all {
					if !st.known {
						continue
					}
					fmt.Fprintf(&b, "%s  %s/%s  has: %s\n", st.Name, st.OS, st.Arch, strings.Join(st.Has, ","))
				}
				if b.Len() == 0 {
					return "machines answer on the network, but none showed that it is the user's: AXON_ENVD_TOKEN has to be the same on both", nil
				}
				return b.String(), nil
			},
		},
		e.execTool(),
		e.outputTool(),
		{
			Name:        "env_put",
			Description: "env_put(env, src, path) → copies a file to that machine, outside the shared workspace only (env_exec already sees the project files)",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env":  map[string]any{"type": "string"},
					"src":  map[string]any{"type": "string", "description": "file in this workspace"},
					"path": map[string]any{"type": "string", "description": "where to put it on that machine; relative = its command folder, ~ = its home"},
				},
				"required": []string{"env", "src", "path"},
			},
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				var a struct{ Env, Src, Path string }
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				full, n, err := e.Put(ctx, a.Env, a.Src, a.Path)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("copied %d bytes to %s:%s", n, a.Env, full), nil
			},
		},
		{
			Name:        "env_fetch",
			Description: "env_fetch(env, path, dest) → copies a file from outside that machine's shared workspace into this one (files env_exec writes in the project are already here)",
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
	if strings.EqualFold(String("AXON_ENV_NEIGHBOURS"), "off") {
		return nil
	}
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

// startupAccept is how long a starting axon waits for an address to accept. A
// daemon that accepted is there and may only be busy, so it gets longer: an
// agent that misses it here never sees the other machines.
const startupAccept = 400 * time.Millisecond

// FindEnvs returns the environments' handle when a daemon answers on this
// machine or at an AXON_ENVS address, and nil when none does: then axon runs
// its tools locally, as if environments did not exist. It never starts a
// daemon; the environment does that. The probe is short, so an axon with no
// daemons around pays well under a second.
//
//	AXON_ENVS            extra daemon addresses, host[:port], comma separated; "off" skips the probe
//	AXON_ENV_NEIGHBOURS  "off" looks only at this machine and the AXON_ENVS addresses
//	AXON_ENVD_TOKEN      sent to daemons outside this machine and the private network
//	AXON_ENV_SHARE       this workspace's SMB share (//host/name), mounted by daemons that run commands
//	AXON_ENV_SHARE_USER  credentials for it, when it needs them
//	AXON_ENV_SHARE_PASS
func FindEnvs(ctx context.Context, workdir string) *Envs {
	addrs, ok := envAddrs()
	if !ok {
		return nil
	}
	e := &Envs{Addrs: addrs[1:], Token: String("AXON_ENVD_TOKEN"), Share: String("AXON_ENV_SHARE"),
		User: String("AXON_ENV_SHARE_USER"), Pass: String("AXON_ENV_SHARE_PASS"), Local: workdir}

	if !e.anyone(ctx, addrs) && !daemonLivesHere() {
		return nil
	}
	return e
}

// anyone is whether a daemon answers at one of the addresses. The first to
// answer is enough: one that is busy or off holds up nobody.
func (e *Envs) anyone(ctx context.Context, addrs []string) bool {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan bool, len(addrs))
	for _, a := range addrs {
		go func() { answers <- len(e.probeWithin(ctx, startupAccept, []string{a})) > 0 }()
	}
	for range addrs {
		if <-answers {
			return true
		}
	}
	return false
}

// daemonLivesHere is whether this machine has had a daemon. One that doesn't
// answer is then only starting again, after an update or with the computer.
func daemonLivesHere() bool {
	_, err := os.Stat(EnvStateDir())
	return err == nil
}

// EnvStateDir is where this machine's daemon keeps its own things. Only the
// daemon makes it.
func EnvStateDir() string { return filepath.Join(configHome(), "axon", "env-state") }

// EnvOffer finds daemons on other machines when this machine runs none: the
// cue to offer installing one here, so the others can run commands on it.
// Nil when this machine already has one, nobody else is around, or AXON_ENVS
// is off. It reads the network neighbours, so it takes up to a second: call it
// off the startup path.
func EnvOffer(ctx context.Context) []EnvStatus {
	addrs, ok := envAddrs()
	if !ok {
		return nil
	}
	e := &Envs{Addrs: addrs[1:], Token: String("AXON_ENVD_TOKEN")}
	if len(e.probeWithin(ctx, startupAccept, addrs[:1])) > 0 {
		return nil
	}
	return e.Discover(ctx)
}

// envAddrs is localhost's daemon first, then AXON_ENVS (host[:port], comma
// separated). ok is false when AXON_ENVS is "off".
func envAddrs() (addrs []string, ok bool) {
	list := String("AXON_ENVS")
	if strings.EqualFold(list, "off") {
		return nil, false
	}
	addrs = []string{LocalEnvAddr()}
	for _, a := range strings.Split(list, ",") {
		if a = strings.TrimSpace(a); a != "" {
			if _, _, err := net.SplitHostPort(a); err != nil {
				a = net.JoinHostPort(a, fmt.Sprint(EnvPort))
			}
			addrs = append(addrs, a)
		}
	}
	return addrs, true
}
