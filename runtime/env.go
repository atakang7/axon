package axon

// env.go: lightweight HTTP client for environment daemons (`axon env`, implemented
// in package github.com/atakang7/axon/v2/env). The runtime only discovers daemons
// and exposes env_* tools when one answers; it never imports the daemon server.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/env/mirror"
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

	trusted bool // set by the client: see Trusted
}

// EnvCheckInHeader marks a /status call from another daemon; its value is the
// port that daemon listens on, so the one called can list it under seen.
const EnvCheckInHeader = "X-Axon-Env-Port"

// EnvCheckInName carries the caller's name, so a daemon reaching itself
// through one of its own addresses does not list itself.
const EnvCheckInName = "X-Axon-Env-Name"

// EnvExecReq is the JSON request body for POST /exec on an environment daemon.
type EnvExecReq struct {
	Command   string `json:"command"`
	Dir       string `json:"dir,omitempty"` // relative to the mounted share; absolute is used as is
	Timeout   int    `json:"timeout,omitempty"`
	Workspace string `json:"workspace,omitempty"` // runs the command in that project's copy on this machine
}

// EnvExecResp is the JSON response body for POST /exec on an environment daemon.
type EnvExecResp struct {
	Output string `json:"output"`
	Exit   int    `json:"exit"`
}

// Envs finds daemons and talks to them.
type Envs struct {
	Addrs []string // configured host:port, tried first
	Token string
	Share string // //host/name of this axon's workspace, mounted on demand
	User  string // SMB credentials for Share, when it needs them
	Pass  string
	Local string // this axon's workspace folder, where fetched files land

	// TrustPeer reports whether the private network vouches for the machine at
	// a host:port that was only discovered. Nil vouches for none.
	TrustPeer func(ctx context.Context, addr string) bool

	CheckInPort int    // set by a daemon: sent with /status so the one called lists it under seen
	CheckInName string // and its name, so it is not listed by itself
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
// at several addresses is listed once, under the earliest it can be trusted at.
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
	var (
		mu    sync.Mutex
		found = map[string]EnvStatus{}
		order = map[string]int{}
		wg    sync.WaitGroup
	)
	// An address with nobody there is given up on quickly. One that accepted
	// the connection is a machine that may only be busy, so it gets longer.
	transport := &http.Transport{DialContext: (&net.Dialer{Timeout: 700 * time.Millisecond}).DialContext, DisableKeepAlives: true}
	probe := &http.Client{Transport: transport, Timeout: 4 * time.Second}
	for i, a := range dedupe(addrs) {
		wg.Add(1)
		go func(i int, addr string) {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/status", nil)
			if e.CheckInPort > 0 {
				req.Header.Set(EnvCheckInHeader, strconv.Itoa(e.CheckInPort))
				req.Header.Set(EnvCheckInName, e.CheckInName)
			}
			req, proven := e.challenge(req)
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
			st.trusted = e.trusts(ctx, addr, proven(resp))
			mu.Lock()
			// Another machine using a name of yours must not hide yours.
			prev, ok := order[st.Name]
			better := st.trusted && !found[st.Name].trusted
			if !ok || better || (i < prev && st.trusted == found[st.Name].trusted) {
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
			if st.Name == name && st.trusted {
				return st, nil
			}
		}
	}
	all := e.Discover(ctx)
	e.foundMu.Lock()
	e.found, e.foundAt = all, time.Now()
	e.foundMu.Unlock()
	for _, st := range all {
		if st.Name == name {
			return st, st.mustTrust()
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
	var before mirrored
	if e.Share == "" && e.Local != "" {
		ws = mirror.WorkspaceID(e.Local)
		pctx, cancel := context.WithTimeout(ctx, mirrorTimeout)
		before, err = e.pushMirror(pctx, st.Addr, ws)
		cancel()
		if err != nil {
			return "", 0, fmt.Errorf("copying the project to %s: %w", name, err)
		}
	}
	resp, err := e.post(ctx, st.Addr, "/exec", EnvExecReq{Command: command, Dir: dir, Timeout: timeout, Workspace: ws})
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	var r EnvExecResp
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", 0, err
	}
	if ws != "" {
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mirrorTimeout)
		note, err := e.pullMirror(pctx, st.Addr, ws, before)
		cancel()
		if note != "" {
			r.Output += "\n[axon: " + note + "]"
		}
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
					fmt.Fprintf(&b, "%s  %s/%s  has: %s\n", st.Name, st.OS, st.Arch, strings.Join(st.Has, ","))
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

// FindEnvs returns the environments' handle when a daemon answers on this
// machine or at an AXON_ENVS address, and nil when none does: then axon runs
// its tools locally, as if environments did not exist. It never starts a
// daemon; the environment does that. The probe is short, so an axon with no
// daemons around pays well under a second.
//
//	AXON_ENVS            extra daemon addresses, host[:port], comma separated; "off" skips the probe
//	AXON_ENV_NEIGHBOURS  "off" looks only at this machine and the AXON_ENVS addresses
//	AXON_ENVD_TOKEN      sent to daemons outside this machine and the tailnet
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

	ctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	if len(e.probe(ctx, addrs)) == 0 {
		return nil
	}
	return e
}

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
	local, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	if len(e.probe(local, addrs[:1])) > 0 {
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

// Near returns this machine's daemon and the trusted ones that checked in with
// it, without looking around the network. None when no daemon runs here.
func (e *Envs) Near(ctx context.Context) []EnvStatus {
	self, ok := e.Self(ctx)
	if !ok {
		return nil
	}
	var near []EnvStatus
	for _, st := range e.probe(ctx, append([]string{self.Addr}, self.Seen...)) {
		if st.Trusted() {
			near = append(near, st)
		}
	}
	return near
}

// Self is the daemon on this machine, if one runs.
func (e *Envs) Self(ctx context.Context) (EnvStatus, bool) {
	got := e.probe(ctx, []string{LocalEnvAddr()})
	if len(got) == 0 {
		return EnvStatus{}, false
	}
	return got[0], true
}
