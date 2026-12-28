package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"sync"
	"time"
)

// Port is where a machine's daemon listens.
const Port = 19337

// Status is what a machine says about itself.
type Status struct {
	Name    string `json:"name"`
	OS      string `json:"os"`
	Share   string `json:"share,omitempty"`   // which shared folder is open here
	Folder  string `json:"folder,omitempty"`  // where it is here
	Offers  bool   `json:"offers,omitempty"`  // it is kept on this machine
	Problem string `json:"problem,omitempty"` // why it is not here
}

// Daemon is one machine's door: it refuses strangers, runs programs by name,
// and keeps the shared folder open.
type Daemon struct {
	Name string
	Dir  string // where axon keeps its settings on this machine
	Net  *Tailnet
	// Log gets a line when something changes. Nil is silent.
	Log func(string)
	// CanAsk lets administrator rights be asked for on the terminal.
	CanAsk bool

	port   int // where other daemons listen; tests change it
	opener func(ctx context.Context, addr string, s Share) (string, error)

	mu      sync.Mutex
	folder  string
	id      string
	offers  bool
	problem string
	keeper  string // the machine that last offered the folder

	programs programs
}

// Serve answers on every address of this machine until ctx ends.
func (d *Daemon) Serve(ctx context.Context) error {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(Port))
	if err != nil {
		return err
	}
	return d.serve(ctx, ln)
}

func (d *Daemon) serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{Handler: d.Handler(), ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	defer d.stopAll()
	go d.keepFolder(ctx)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Handler is the daemon's whole API. Every route is behind guard.
func (d *Daemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", d.guard(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, d.Status()) }))
	mux.HandleFunc("GET /share", d.guard(d.serveShare))
	d.programRoutes(mux)
	return mux
}

// serveShare hands the shared folder's password to the owner's other devices.
func (d *Daemon) serveShare(w http.ResponseWriter, r *http.Request) {
	if host, _, _ := net.SplitHostPort(r.RemoteAddr); net.ParseIP(host).IsLoopback() {
		http.Error(w, "this machine keeps the folder itself", http.StatusForbidden)
		return
	}
	s, err := loadShare(d.Dir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if s == nil {
		http.Error(w, "no shared folder here", http.StatusNotFound)
		return
	}
	out := *s
	out.Folder = ""
	writeJSON(w, out)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// Status is this machine as it is now.
func (d *Daemon) Status() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Status{Name: d.Name, OS: runtime.GOOS, Share: d.id, Folder: d.folder, Offers: d.offers, Problem: d.problem}
}

// Place is where a folder of the shared folder id is on this machine. rel is
// inside it, with slashes. It fails when the shared folder is not here now:
// work must never start on a copy or an empty folder.
func (d *Daemon) Place(id, rel string) (string, error) {
	folder, open, err := d.open()
	if err != nil {
		return "", err
	}
	if id != open {
		return "", errors.New("another shared folder is open here")
	}
	return folderIn(folder, rel)
}

// Project is Place for a project by name.
func (d *Daemon) Project(name string) (string, error) {
	folder, _, err := d.open()
	if err != nil {
		return "", err
	}
	return projectIn(folder, name)
}

// open is the shared folder, if it answers right now.
func (d *Daemon) open() (string, string, error) {
	d.mu.Lock()
	folder, id, problem := d.folder, d.id, d.problem
	d.mu.Unlock()
	if folder == "" {
		if problem == "" {
			problem = "not opened yet"
		}
		return "", "", fmt.Errorf("the shared folder is not here: %s", problem)
	}
	if !marked(folder, id) {
		return "", "", errors.New("the shared folder is not here: its machine does not answer")
	}
	return folder, id, nil
}

const folderEvery = 30 * time.Second

func (d *Daemon) keepFolder(ctx context.Context) {
	for {
		_ = d.Open(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(folderEvery):
		}
	}
}

// Open makes sure the shared folder is on this machine, and remembers why
// when it is not.
func (d *Daemon) Open(ctx context.Context) error {
	folder, id, offers, err := d.find(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	problem := ""
	if err != nil {
		problem = err.Error()
	}
	d.mu.Lock()
	changed := folder != d.folder || problem != d.problem
	d.folder, d.id, d.offers, d.problem = folder, id, offers, problem
	d.mu.Unlock()
	if changed && d.Log != nil {
		if problem != "" {
			d.Log("shared folder: " + problem)
		} else {
			d.Log("shared folder: " + folder)
		}
	}
	return err
}

// ErrNoShare means none of the owner's machines offers a shared folder.
var ErrNoShare = errors.New(`no machine offers one; run "axon env share FOLDER" on the machine that should keep it`)

func (d *Daemon) find(ctx context.Context) (folder, id string, offers bool, err error) {
	own, err := loadShare(d.Dir)
	if err != nil {
		return "", "", false, err
	}
	if own != nil {
		if !marked(own.Folder, own.ID) {
			return "", "", false, fmt.Errorf(`%s is gone; run "axon env share FOLDER" again`, own.Folder)
		}
		return own.Folder, own.ID, true, nil
	}
	addr, s, err := d.offered(ctx)
	if errors.Is(err, ErrNoShare) {
		d.mu.Lock()
		folder, id, keeper := d.folder, d.id, d.keeper
		d.mu.Unlock()
		if folder != "" && marked(folder, id) {
			return folder, id, false, nil // its daemon is away, the folder is not
		}
		if keeper != "" {
			err = fmt.Errorf("%s keeps it and does not answer", keeper)
		}
	}
	if err != nil {
		return "", "", false, err
	}
	open := d.opener
	if open == nil {
		c, err := newConnector(d.Dir, d.CanAsk)
		if err != nil {
			return "", "", false, err
		}
		open = c.connect
	}
	folder, err = open(ctx, addr, s)
	return folder, s.ID, false, err
}

// offered asks the owner's machines which one keeps the shared folder.
func (d *Daemon) offered(ctx context.Context) (string, Share, error) {
	machines, err := d.Net.Machines(ctx)
	if err != nil {
		return "", Share{}, err
	}
	type answer struct {
		Machine
		share *Share
	}
	port := d.port
	if port == 0 {
		port = Port
	}
	answers := make(chan answer, len(machines))
	asked := 0
	for _, m := range machines {
		if !m.Online {
			continue
		}
		asked++
		go func() { answers <- answer{m, askShare(ctx, m.Addr, port)} }()
	}
	var found []answer
	for range asked {
		if a := <-answers; a.share != nil {
			found = append(found, a)
		}
	}
	switch len(found) {
	case 0:
		return "", Share{}, ErrNoShare
	case 1:
		d.mu.Lock()
		d.keeper = found[0].Name
		d.mu.Unlock()
		return found[0].Addr, *found[0].share, nil
	}
	return "", Share{}, fmt.Errorf("both %s and %s offer one; there can be only one", found[0].Name, found[1].Name)
}

// The call goes straight to the machine: a proxy would see the password.
var direct = &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func askShare(ctx context.Context, addr string, port int) *Share {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+net.JoinHostPort(addr, strconv.Itoa(port))+"/share", nil)
	if err != nil {
		return nil
	}
	res, err := direct.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var s Share
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&s) != nil || !s.valid() {
		return nil
	}
	return &s
}

// valid keeps anything but plain words out of commands and settings files.
func (s Share) valid() bool {
	for _, v := range []string{s.ID, s.Name, s.User, s.Password} {
		if v == "" || len(v) > 128 {
			return false
		}
		for _, r := range v {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' && v[0] != '-') {
				return false
			}
		}
	}
	return true
}
