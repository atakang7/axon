// Package client finds environment daemons (`axon env`, implemented in package
// env) and talks to them. It also holds what both sides say on the wire, so
// neither the daemon nor the agent has to import the other.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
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

	"github.com/atakang7/axon/v2/daemon/mirror"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// Port is the daemon's default port, next to the browser hub's 19335.
const Port = 19336

// LocalAddr is where this machine's daemon answers: AXON_ENV_LISTEN, the
// address the daemon was told to listen on, or the default port.
func LocalAddr() string {
	host, port, err := net.SplitHostPort(setting("AXON_ENV_LISTEN"))
	if err != nil || port == "" {
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(Port))
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// MachineName is what this machine calls itself: AXON_ENV_NAME, or its host name.
func MachineName() string {
	if name := setting("AXON_ENV_NAME"); name != "" {
		return name
	}
	host, _ := os.Hostname()
	return strings.ToLower(host)
}

func setting(key string) string { return strings.TrimSpace(os.Getenv(key)) }

// Status is what a daemon says about itself.
type Status struct {
	Name   string   `json:"name"`
	OS     string   `json:"os"`
	Arch   string   `json:"arch"`
	Has    []string `json:"has"`              // tools found on PATH: git, go, node, python, docker, nvidia-smi…
	Folder string   `json:"folder,omitempty"` // the folder this machine offers; commands run here by default
	Mount  string   `json:"mount,omitempty"`  // where another machine's shared workspace is mounted, when it is
	Share  string   `json:"share,omitempty"`  // which share is mounted there
	Addr   string   `json:"addr,omitempty"`   // filled by the client: where it answered
	Seen   []string `json:"seen,omitempty"`   // other daemons that checked in lately, host:port
	// Waiting says the daemon knows the caller's key but has no yes for it yet.
	Waiting bool `json:"waiting,omitempty"`

	trusted bool // set by the client: see Trusted
}

// CheckInHeader marks a /status call from another daemon; its value is the
// port that daemon listens on, so the one called can list it under seen.
const CheckInHeader = "X-Axon-Env-Port"

// CheckInNameHeader carries the caller's name, so a daemon reaching itself
// through one of its own addresses does not list itself.
const CheckInNameHeader = "X-Axon-Env-Name"

// JobHeader names the job a call belongs to, so a yes for one job does not ask
// again at its every step, and counts for no other job.
const JobHeader = "X-Axon-Job"

// MachineHeader names, by address, the machine a call to this one's daemon is for.
const MachineHeader = "X-Axon-Machine"

// MachinesPath lists the machines a daemon can reach, itself first. With ?name=
// it looks around again when it does not know that one yet.
const MachinesPath = "/machines"

// MayPath is where an agent asks its daemon before it uses a tool. The answer is
// 204 for yes, and 403 with the reason for no.
const MayPath = "/v1/may"

// RulesEnv is set for the agents a daemon starts: they ask it first.
const RulesEnv = "AXON_RULES"

// Machine is one entry of that list.
type Machine struct {
	Status
	Trusted bool `json:"trusted"`
}

// ExecReq is the JSON request body for POST /exec on an environment daemon.
type ExecReq struct {
	Command   string `json:"command"`
	Dir       string `json:"dir,omitempty"` // relative to the mounted share; absolute is used as is
	Timeout   int    `json:"timeout,omitempty"`
	Workspace string `json:"workspace,omitempty"` // runs the command in that project's copy on this machine
}

// ExecResp is the JSON response body for POST /exec on an environment daemon.
type ExecResp struct {
	Output string `json:"output"`
	Exit   int    `json:"exit"`
}

// Envs finds daemons and talks to them.
type Envs struct {
	// Via is this machine's daemon, when it does the looking and carries every
	// call to the other machines. An agent has no road of its own.
	Via   string
	Addrs []string    // configured host:port, tried first
	Keys  *trust.Keys // whose key this caller shows; without one nothing answers
	Share string      // //host/name of this axon's workspace, mounted on demand
	User  string      // SMB credentials for Share, when it needs them
	Pass  string
	Local string // this axon's workspace folder, where fetched files land
	// Allow says whether the agent may read, or write, a path on this machine.
	// Nil allows all. These tools run beside the agent's sandbox, not in it.
	Allow func(path string, write bool) error

	CheckInPort int    // set by a daemon: sent with /status so the one called lists it under seen
	CheckInName string // and its name, so it is not listed by itself
	http        *http.Client

	foundMu sync.Mutex
	found   []Status // last Discover, reused by find for foundFor
	foundAt time.Time
}

func (e *Envs) client() *http.Client {
	if e.http == nil {
		e.http = e.Keys.Client(0) // a long command may run for hours
		e.http.Transport = jobRoad{rand.Text(), e.Via, e.http.Transport}
	}
	return e.http
}

// jobRoad marks everything one agent session sends as one job, and hands what
// is for another machine to via, when there is one.
type jobRoad struct {
	job, via string
	next     http.RoundTripper
}

func (j jobRoad) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(JobHeader, j.job)
	if j.via != "" && r.URL.Host != j.via {
		r.Header.Set(MachineHeader, r.URL.Host)
		r.URL.Host, r.Host = j.via, j.via
	}
	return j.next.RoundTrip(r)
}

// Discover returns every daemon that answers: this machine's first, then the
// configured ones, then the network neighbours on Port. A machine reached
// at several addresses is listed once, under the earliest it can be trusted at.
//
// Daemons list the daemons that checked in with them under seen; those are
// probed too, one hop, so a machine that cannot see another on its own
// network (a pod) still finds it through a daemon that can.
func (e *Envs) Discover(ctx context.Context) []Status {
	if e.Via != "" {
		return e.ask(ctx, "")
	}
	addrs := []string{LocalAddr()}
	addrs = append(addrs, e.Addrs...)
	for _, ip := range neighbourIPs(ctx) {
		addrs = append(addrs, net.JoinHostPort(ip, fmt.Sprint(Port)))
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

// ask has this machine's daemon say which machines there are.
func (e *Envs) ask(ctx context.Context, name string) []Status {
	if e.Keys == nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, trust.URL(e.Via)+MachinesPath+"?name="+url.QueryEscape(name), nil)
	if err != nil {
		return nil
	}
	resp, err := e.client().Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var list []Machine
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&list) != nil {
		return nil
	}
	found := make([]Status, len(list))
	for i, m := range list {
		found[i] = m.Status
		found[i].trusted = m.Trusted
		if i == 0 {
			found[i].Addr = e.Via
		}
	}
	return found
}

// probe asks each address for /status once, in parallel, and keeps the
// daemons that answer, in address order.
func (e *Envs) probe(ctx context.Context, addrs []string) []Status {
	return e.knock(ctx, addrs, 700*time.Millisecond)
}

// quickKnock is for an axon that starts: one with no daemons around must not
// feel it. It bounds only the connecting, because a daemon that picked up may
// be busy, and missing it costs the agent its devices for the whole session.
const quickKnock = 400 * time.Millisecond

// knock is probe with its own limit for the connecting.
func (e *Envs) knock(ctx context.Context, addrs []string, connect time.Duration) []Status {
	var (
		mu    sync.Mutex
		found = map[string]Status{}
		order = map[string]int{}
		wg    sync.WaitGroup
	)
	// An address with nobody there is given up on quickly. One that accepted
	// the connection is a machine that may only be busy, so it gets longer.
	if e.Keys == nil {
		return nil
	}
	transport := &http.Transport{TLSClientConfig: e.Keys.LookingTLS(), DialContext: (&net.Dialer{Timeout: connect}).DialContext, DisableKeepAlives: true}
	probe := &http.Client{Transport: transport, Timeout: 4 * time.Second}
	for i, a := range dedupe(addrs) {
		wg.Add(1)
		go func(i int, addr string) {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, trust.URL(addr)+"/status", nil)
			if e.CheckInPort > 0 {
				req.Header.Set(CheckInHeader, strconv.Itoa(e.CheckInPort))
				req.Header.Set(CheckInNameHeader, e.CheckInName)
			}
			resp, err := probe.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			var st Status
			if resp.StatusCode != http.StatusOK || resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 || json.NewDecoder(resp.Body).Decode(&st) != nil || st.Name == "" {
				return
			}
			st.Addr = addr
			e.recognise(&st, resp.TLS.PeerCertificates[0])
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

	out := make([]Status, 0, len(found))
	for _, st := range found {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return order[out[i].Name] < order[out[j].Name] })
	return out
}

// foundFor is how long find trusts the last Discover. Probing the
// network costs most of a second; doing it on every command adds up.
const foundFor = time.Minute

func (e *Envs) find(ctx context.Context, name string) (Status, error) {
	e.foundMu.Lock()
	recent, at := e.found, e.foundAt
	e.foundMu.Unlock()
	if time.Since(at) < foundFor {
		for _, st := range recent {
			if st.Name == name && st.trusted {
				return st, nil
			}
		}
	}
	var all []Status
	if e.Via != "" {
		all = e.ask(ctx, name)
	} else {
		all = e.Discover(ctx)
	}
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
	return Status{}, fmt.Errorf("no environment %q (found: %s)", name, strings.Join(names, ", "))
}

func (e *Envs) post(ctx context.Context, addr, path string, body any) (*http.Response, error) {
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, trust.URL(addr)+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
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
// An agent that may not read this folder runs the command without it.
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
	if e.Share == "" && e.Local != "" && e.allow(e.Local, false) == nil {
		ws = mirror.WorkspaceID(e.Local)
		pctx, cancel := context.WithTimeout(ctx, mirrorTimeout)
		before, err = e.pushMirror(pctx, st.Addr, ws)
		cancel()
		if err != nil {
			return "", 0, fmt.Errorf("copying the project to %s: %w", name, err)
		}
	}
	resp, err := e.post(ctx, st.Addr, "/exec", ExecReq{Command: command, Dir: dir, Timeout: timeout, Workspace: ws})
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	var r ExecResp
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

func (e *Envs) allow(path string, write bool) error {
	if e.Allow == nil {
		return nil
	}
	return e.Allow(path, write)
}

// Put copies src, a file in this axon's workspace, to path on the named
// environment; a relative path lands where its commands run. It returns the
// full path written there.
func (e *Envs) Put(ctx context.Context, name, src, path string) (string, int64, error) {
	if !filepath.IsAbs(src) {
		src = filepath.Join(e.Local, src)
	}
	if err := e.allow(src, false); err != nil {
		return "", 0, err
	}
	st, err := e.find(ctx, name)
	if err != nil {
		return "", 0, err
	}
	f, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, trust.URL(st.Addr)+"/put?path="+url.QueryEscape(path), f)
	if err != nil {
		return "", 0, err
	}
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
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(e.Local, dest)
	}
	if err := e.allow(dest, true); err != nil {
		return 0, err
	}
	st, err := e.find(ctx, name)
	if err != nil {
		return 0, err
	}
	resp, err := e.post(ctx, st.Addr, "/fetch", map[string]string{"path": path})
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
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

// neighbourIPs lists the IPv4 addresses this machine has recently talked to,
// from the OS neighbour table. Nothing is scanned.
func neighbourIPs(ctx context.Context) []string {
	if strings.EqualFold(setting("AXON_ENV_NEIGHBOURS"), "off") {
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

// Find returns the environments' handle when this machine's daemon answers, and
// nil when it does not: then axon runs its tools locally, as if environments did
// not exist. It never starts a daemon; the environment does that. The probe is
// short, so an axon without one pays well under a second. Every other machine is
// reached through that daemon, and sees whose keys call.
//
//	AXON_ENVS            extra addresses the daemon looks at, host[:port], comma separated; "off" skips the probe
//	AXON_ENV_NEIGHBOURS  "off" looks only at this machine and the AXON_ENVS addresses
//	AXON_KEY_DIR         where this machine's key and the machines you approved are kept
//	AXON_ENV_SHARE       this workspace's SMB share (//host/name), mounted by daemons that run commands
//	AXON_ENV_SHARE_USER  credentials for it, when it needs them
//	AXON_ENV_SHARE_PASS
func Find(ctx context.Context, keys *trust.Keys, workdir string) *Envs {
	addrs, ok := addrsToTry()
	if !ok {
		return nil
	}
	e := &Envs{Via: addrs[0], Keys: keys, Share: setting("AXON_ENV_SHARE"),
		User: setting("AXON_ENV_SHARE_USER"), Pass: setting("AXON_ENV_SHARE_PASS"), Local: workdir}

	if len(e.knock(ctx, addrs[:1], quickKnock)) == 0 {
		return nil
	}
	return e
}

// Offer finds daemons on other machines when this machine runs none: the
// cue to offer installing one here, so the others can run commands on it.
// Nil when this machine already has one, nobody else is around, or AXON_ENVS
// is off. It reads the network neighbours, so it takes up to a second: call it
// off the startup path.
func Offer(ctx context.Context) []Status {
	addrs, ok := addrsToTry()
	if !ok {
		return nil
	}
	keys, err := trust.Open("", MachineName())
	if err != nil {
		return nil
	}
	e := &Envs{Addrs: addrs[1:], Keys: keys}
	if len(e.knock(ctx, addrs[:1], quickKnock)) > 0 {
		return nil
	}
	return e.Discover(ctx)
}

// Configured are the daemon addresses AXON_ENVS names.
func Configured() []string {
	addrs, ok := addrsToTry()
	if !ok {
		return nil
	}
	return addrs[1:]
}

// addrsToTry is localhost's daemon first, then AXON_ENVS (host[:port], comma
// separated). ok is false when AXON_ENVS is "off".
func addrsToTry() (addrs []string, ok bool) {
	list := setting("AXON_ENVS")
	if strings.EqualFold(list, "off") {
		return nil, false
	}
	addrs = []string{LocalAddr()}
	for _, a := range strings.Split(list, ",") {
		if a = strings.TrimSpace(a); a != "" {
			if _, _, err := net.SplitHostPort(a); err != nil {
				a = net.JoinHostPort(a, fmt.Sprint(Port))
			}
			addrs = append(addrs, a)
		}
	}
	return addrs, true
}

// Near returns this machine's daemon and the trusted ones that checked in with
// it, without looking around the network. None when no daemon runs here.
func (e *Envs) Near(ctx context.Context) []Status {
	self, ok := e.Self(ctx)
	if !ok {
		return nil
	}
	var near []Status
	for _, st := range e.probe(ctx, append([]string{self.Addr}, self.Seen...)) {
		if st.Trusted() {
			near = append(near, st)
		}
	}
	return near
}

// Self is the daemon on this machine, if one runs.
func (e *Envs) Self(ctx context.Context) (Status, bool) {
	got := e.probe(ctx, []string{LocalAddr()})
	if len(got) == 0 {
		return Status{}, false
	}
	return got[0], true
}
