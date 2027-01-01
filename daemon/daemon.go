// Package env implements Axon's environment daemon (`axon env`):
// one HTTP server per machine that executes commands, mirrors workspaces,
// hosts the control plane, feedback router, dossier, and timers.
package daemon

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/mirror"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/relay"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/internal/records"
)

// envSeenFor is how long a daemon that checked in stays listed.
const envSeenFor = 15 * time.Minute

// envCheckInEvery is how often a daemon checks in with the daemons it finds.
const envCheckInEvery = 3 * time.Minute

// Daemon serves one machine to axon.
type Daemon struct {
	Name     string
	Folder   string // the folder this machine offers; commands run here by default
	MountDir string // where other machines' shares are mounted; default ~/axon-share
	// Desktop says someone could be sitting at this machine.
	Desktop bool
	// VoiceDir overrides where local Axon agent presence/inbox files live.
	VoiceDir string
	// PIDAlive, if set, drops cards of agents that ended without saying so.
	PIDAlive func(int) bool
	// Control exposes the native stateful /v1/acp control plane
	// when non-nil.
	Control home.Fleet
	// Timers serves /v1/timers, durable wall-clock timers kept by the daemon,
	// when non-nil.
	Timers http.Handler
	// Helper is pc-helper; nil where nobody sits.
	Helper Helper
	// Relay serves /v1/relay/* for idempotent cross-machine ACP delivery.
	Relay *relay.Server
	// IsHub marks this daemon as a Hub machine (whose outside door never opens).
	IsHub bool
	// HubDir, when set, is the Hub state directory used to verify signed
	// manifests and look up authoritative app/agent capabilities.
	HubDir string
	// MembersDir is the Hub whose members apps are shown when this daemon does not
	// verify against one itself.
	MembersDir string
	// PolicyTrace is where every decision is written; decisions.jsonl in
	// StateDir when empty.
	PolicyTrace string
	// StateDir, when set, persists durable daemon state (such as relay dedup).
	StateDir string
	// StateWriter records live agent state transitions for this machine to the
	// local durable queue and ClickHouse.
	StateWriter *state.Writer
	// StateStore reads cross-machine agent state from ClickHouse when configured.
	StateStore *state.ClickHouseStore
	// Keys is this machine's key and the machines it approved. Every caller must
	// show one of them; where it calls from does not count.
	Keys *trust.Keys

	gate gate
	near near

	mu     sync.Mutex
	mount  string
	share  string
	seen   map[string]time.Time // host:port of daemons that checked in
	agents map[string]home.Card // live agent telemetry registered with this daemon

	running atomic.Int64 // commands running now; an update restart waits for 0
}

// Busy reports how many commands are running, so a restart can wait them out.
func (d *Daemon) Busy() int64 { return d.running.Load() }

var envProbes = []string{"git", "go", "node", "python", "python3", "docker", "nvidia-smi", "rg"}

func (d *Daemon) status() client.Status {
	var has []string
	for _, p := range envProbes {
		if _, err := exec.LookPath(p); err == nil {
			has = append(has, p)
		}
	}
	if d.Desktop {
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
	return client.Status{Name: d.Name, OS: runtime.GOOS, Arch: runtime.GOARCH, Has: has, Folder: d.Folder, Mount: d.mount, Share: d.share, Seen: seen}
}

// noteKnock remembers a machine without a yes, so you can give it one.
func (d *Daemon) noteKnock(r *http.Request) {
	name, pub, ok := d.Keys.Knocking(r)
	if !ok {
		return
	}
	addr, _, _ := net.SplitHostPort(r.RemoteAddr)
	if d.Keys.Waiting.Add(name, pub, addr) {
		log.Printf("axon env %q: %q at %s wants to join (key %s); axon key approve lets it in", d.Name, name, addr, key.FingerprintOf(pub))
	}
}

// noteCheckIn remembers a daemon that called /status with its port, so
// machines that cannot see it themselves learn of it from here. Loopback
// callers are left out: they are this machine.
func (d *Daemon) noteCheckIn(r *http.Request) {
	port, err := strconv.Atoi(r.Header.Get(client.CheckInHeader))
	if err != nil || port <= 0 || port > 65535 {
		return
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); err != nil || ip == nil || ip.IsLoopback() || r.Header.Get(client.CheckInNameHeader) == d.Name {
		return
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.seen == nil {
		d.seen = map[string]time.Time{}
	}
	if _, known := d.seen[addr]; !known {
		d.near.lookAgain()
	}
	d.seen[addr] = time.Now()
}

// checkIn calls every daemon this machine can find, now and every few
// minutes, saying which port it listens on: they list it under seen, so a
// machine that cannot find this one (a pod sees no LAN neighbours) still can.
func (d *Daemon) checkIn(ctx context.Context, port int) {
	d.near.start(&client.Envs{Keys: d.Keys, Addrs: client.Configured(), CheckInPort: port, CheckInName: d.Name})
	for {
		d.look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-d.near.again:
		case <-time.After(envCheckInEvery):
		}
	}
}

// Handler is the daemon's HTTP API.
func (d *Daemon) Handler() http.Handler {
	d.near.again = make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		if _, err := d.Keys.Authenticate(r); err != nil {
			d.noteKnock(r)
			writeJSON(w, client.Status{Name: d.Name, Waiting: true})
			return
		}
		d.noteCheckIn(r)
		writeJSON(w, d.status())
	})
	mux.HandleFunc("POST /exec", d.auth(d.carry(d.handleExec)))
	mux.HandleFunc("POST /fetch", d.auth(d.carry(d.handleFetch)))
	mux.HandleFunc("POST /mount", d.auth(d.carry(d.handleMount)))
	mux.HandleFunc("POST /put", d.auth(d.carry(d.handlePut)))
	mux.HandleFunc("POST /mirror/manifest", d.auth(d.carry(d.handleMirrorManifest)))
	mux.HandleFunc("POST /mirror/in", d.auth(d.carry(d.handleMirrorIn)))
	mux.HandleFunc("POST /mirror/out", d.auth(d.carry(d.handleMirrorOut)))
	mux.HandleFunc("POST "+client.MayPath, d.auth(d.handleMayUse))
	mux.HandleFunc("GET "+home.MachinesPath, d.auth(d.handleMachines))
	mux.HandleFunc("/clickhouse/", d.auth(d.handleDatabase))
	mux.HandleFunc("GET "+home.AgentsPath, d.auth(d.carry(d.handleAgentsList)))
	mux.HandleFunc("POST /agents/register", d.auth(d.handleAgentRegister))
	mux.HandleFunc("POST /agents/{id}/cmd", d.auth(d.handleAgentCmd))
	mux.HandleFunc("DELETE /agents/{id}", d.auth(d.handleAgentDelete))
	mux.HandleFunc("POST "+home.LinePath, d.auth(d.handleWindow))
	mux.HandleFunc("GET /v1/state", d.auth(d.handleStateNow))
	mux.HandleFunc("GET /v1/state/stream", d.auth(d.handleStateStream))
	mux.HandleFunc("POST /v1/state/report", d.auth(d.handleStateReport))
	cp := d.Control
	if cp == nil {
		cp = control.NewManager(d.Name, nil)
		d.Control = cp
	}
	cpHandler := control.Handler(cp)
	mux.HandleFunc("POST /v1/pc-helper", d.auth(d.messages("ask pc-helper", d.handlePCHelper)))
	if d.Timers != nil {
		mux.HandleFunc("/v1/timers", d.auth(d.messages("keep a timer", d.Timers.ServeHTTP)))
	}
	rel := d.Relay
	if rel == nil {
		rel = relay.NewServer(
			func(name string) (hub.Manifest, error) {
				return hub.Manifest{Kind: hub.KindAgent, Name: name}, nil
			},
			func(ctx context.Context, m hub.Manifest, env relay.Envelope) (any, error) {
				if env.Method == "exec" {
					var p struct {
						Command string `json:"command"`
					}
					if err := json.Unmarshal(env.Params, &p); err != nil || strings.TrimSpace(p.Command) == "" {
						return nil, errors.New("relay exec: command is required")
					}
					if err := d.decide(ctx, sender(ctx, env), env.MsgID, canExec, outside, "run `"+p.Command+"`"); err != nil {
						return nil, err
					}
					out, code, err := d.runShell(ctx, p.Command)
					if err != nil {
						return nil, err
					}
					return map[string]any{"agent": m.Name, "output": out, "exit": code}, nil
				}
				if err := d.decide(ctx, sender(ctx, env), env.MsgID, canSend, devices, "send a message to "+m.Name); err != nil {
					return nil, err
				}
				return map[string]any{"agent": m.Name, "method": env.Method, "traceparent": env.Traceparent}, nil
			},
		)
		if d.StateDir != "" {
			rel.SetStateFile(filepath.Join(d.StateDir, "relay-seen.json"))
		}
		if d.HubDir != "" {
			hubDir := d.HubDir
			rel.VerifyManifest = func(agent string, raw json.RawMessage) (hub.Manifest, error) {
				if len(raw) == 0 {
					return hub.Manifest{}, hub.ErrBadSignature
				}
				var m hub.Manifest
				if err := json.Unmarshal(raw, &m); err != nil {
					return hub.Manifest{}, hub.ErrBadSignature
				}
				h, err := hub.Open(hubDir, "hub")
				if err != nil {
					return hub.Manifest{}, err
				}
				if err := hub.Verify(h.PublicKey(), m); err != nil {
					return hub.Manifest{}, err
				}
				if agent != "" && !strings.EqualFold(strings.TrimSpace(m.Name), strings.TrimSpace(agent)) {
					return hub.Manifest{}, errors.New("hub: manifest name does not match requested agent")
				}
				if _, active := h.Get(m.Key()); !active {
					return hub.Manifest{}, hub.ErrRevoked
				}
				return m, nil
			}
		}
		rel.Road = d.Keys.Client(0)
		d.Relay = rel
	}
	rel.MayAnswer = d.mayAnswer
	rel.Caller = func(r *http.Request) *relay.From {
		if who := caller(r.Context()); who.Kind != key.Machine {
			return &relay.From{Kind: who.Kind, Name: who.Subject}
		}
		return nil
	}
	rel.MayForward = func(r *http.Request) error {
		if !caller(r.Context()).Local {
			return errors.New(d.Name + " passes on only what is sent from " + d.Name)
		}
		return nil
	}
	rel.Sender = func(r *http.Request, env relay.Envelope) string {
		who := sender(r.Context(), env)
		return string(who.Kind) + ":" + d.nameOf(who)
	}
	relHandler := rel.Handler()
	if d.Relay != nil && d.StateWriter != nil && d.Relay.OnQuestion == nil {
		d.Relay.OnQuestion = func(agent, sessionID, questionID, question string, open bool) {
			agentID := agent
			if agentID == "" {
				agentID = sessionID
			}
			if !strings.Contains(agentID, ":") && d.Name != "" {
				agentID = d.Name + ":" + agentID
			}
			row := state.Row{
				AgentID:   agentID,
				Machine:   d.Name,
				SessionID: sessionID,
				AgentName: agent,
				App:       "agent",
				At:        time.Now().UTC(),
			}
			if open {
				row.State = state.NeedsYou
				row.QuestionID = questionID
				row.Question = question
			} else {
				row.State = state.Working
			}
			d.StateWriter.Record(row, 0)
		}
	}
	mux.HandleFunc("/v1/relay/", d.auth(d.carry(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && !d.may(w, r, canRead, devices, "follow its agents") {
			return
		}
		relHandler.ServeHTTP(w, r)
	})))
	d.hubDoors(mux)
	mux.HandleFunc("GET "+home.RulesPath, d.auth(d.carry(d.handleRules)))
	mux.HandleFunc("POST "+home.RulesPath, d.auth(d.carry(d.handleRules)))
	mux.HandleFunc("/v1/", d.auth(d.carry(d.messages("talk to its agents", cpHandler.ServeHTTP))))
	return mux
}

// sender is who an envelope really comes from. A machine you let in says which
// of its apps or agents asked; nobody else is believed.
func sender(ctx context.Context, env relay.Envelope) node.PeerIdentity {
	who := caller(ctx)
	if who.Kind == key.Machine && env.From != nil && env.From.Kind != key.Machine {
		who.Kind, who.Subject, who.Local = env.From.Kind, env.From.Name, false
	}
	return who
}

// messages lets reading through and asks about the rest: what a window or an
// agent sends to the agents here.
func (d *Daemon) messages(what string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		can := canSend
		if r.Method == http.MethodGet {
			can = canRead
		}
		if r.Method == http.MethodPost && r.URL.Path == home.ACPPath && control.OnlyReads(r) {
			can = canRead
		}
		// Only what runs here may reach through this machine to another: a
		// machine you let in has its own road, with its own rules.
		if r.URL.Query().Get("machine") != "" && !caller(r.Context()).Local {
			http.Error(w, "ask that machine yourself", http.StatusForbidden)
			return
		}
		if d.may(w, r, can, devices, what) {
			h(w, r)
		}
	}
}

type callerKey struct{}

// caller is who sent the request, as its key proved it.
func caller(ctx context.Context) node.PeerIdentity {
	who, _ := ctx.Value(callerKey{}).(node.PeerIdentity)
	return who
}

func (d *Daemon) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who, err := d.Keys.Authenticate(r)
		if err != nil {
			d.noteKnock(r)
			w.Header().Set("Connection", "close")
			http.Error(w, fmt.Sprintf("%s does not know your key; run `axon key approve` there to let this machine in", d.Name), http.StatusForbidden)
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, who)))
	}
}

func (d *Daemon) runShell(ctx context.Context, command string) (string, int, error) {
	if runtime.GOOS == "windows" {
		command = "$PSDefaultParameterValues['Out-File:Encoding']='utf8'; " + command
	}
	cmd := shellCommand(ctx, command)
	cmd.Dir = d.workFolder()
	out := node.NewBoundedBuffer(envOutputCap)
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		code = ee.ExitCode()
		err = nil
	case err != nil:
		code = -1
	}
	return out.String(), code, err
}

const envOutputCap = 64 << 10

func (d *Daemon) handleExec(w http.ResponseWriter, r *http.Request) {
	d.running.Add(1)
	defer d.running.Add(-1)
	var req client.ExecReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Command) == "" {
		http.Error(w, "need command", http.StatusBadRequest)
		return
	}
	if !d.may(w, r, canExec, outside, "run `"+req.Command+"`") {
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
	if ctx.Err() == context.DeadlineExceeded {
		text += fmt.Sprintf("\n[stopped: it ran past its limit of %d s]", req.Timeout)
	}
	writeJSON(w, client.ExecResp{Output: text, Exit: code})
}

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", command)
	}
	return exec.CommandContext(ctx, "sh", "-c", command)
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
			log.Printf("axon env: install %s failed: %v %s", t[0], err, strings.TrimSpace(string(out)))
		} else {
			log.Printf("axon env: installed %s", t[0])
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
	if d.Keys == nil {
		return errors.New("axon env: no key for this machine")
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
	port := ln.Addr().(*net.TCPAddr).Port
	// The agents it starts find it here, and its database through it.
	if err := os.Setenv("AXON_ENV_LISTEN", ln.Addr().String()); err != nil {
		return err
	}
	if err := os.Setenv(client.RulesEnv, "daemon"); err != nil {
		return err
	}
	if d.StateStore != nil {
		if err := os.Setenv(records.RoadEnv, d.StateStore.DB.URL); err != nil {
			return err
		}
	}
	ln = tls.NewListener(door{ln}, d.Keys.ServerTLS())
	go func() { <-ctx.Done(); srv.Close() }()
	go d.checkIn(ctx, port)
	if left, ok := d.Control.(interface{ Resume(context.Context) }); ok {
		go left.Resume(ctx)
	}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// door answers a caller that knocks without a key, as axons from before keys
// do, in words it can show: it has to be started again.
type door struct{ net.Listener }

func (d door) Accept() (net.Conn, error) {
	c, err := d.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &knock{Conn: c}, nil
}

type knock struct {
	net.Conn
	known bool
}

const oldCaller = "this axon is an old version: close it and start it again"

func (k *knock) Read(p []byte) (int, error) {
	n, err := k.Conn.Read(p)
	if k.known || n == 0 {
		return n, err
	}
	k.known = true
	const tlsHello = 0x16
	if p[0] == tlsHello {
		return n, err
	}
	fmt.Fprintf(k.Conn, "HTTP/1.1 426 Upgrade Required\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(oldCaller), oldCaller)
	// Closing with words still unread would take the answer back.
	_ = k.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if half, ok := k.Conn.(*net.TCPConn); ok {
		_ = half.CloseWrite()
	}
	_, _ = io.CopyN(io.Discard, k.Conn, 64<<10)
	_ = k.Conn.Close()
	return 0, errors.New("a caller without a key")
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
