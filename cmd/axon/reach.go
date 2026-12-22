package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/fleet"
	"github.com/atakang7/axon/v2/internal/netx"
	"github.com/atakang7/axon/v2/internal/together"
)

// reach does things at any of the user's machines: its sound, screen, windows,
// browser and files. "Pause the music" is about the machine they are at or
// were at last, not about the one that happens to answer them.
type reach struct {
	self  string
	group *together.Group // nil: this machine only
	tools func() *desk.Toolset
}

const reachPath = "/v1/reach"

// reachWait covers a look at a screen by a model; reachMost a file with it.
const (
	reachWait = 45 * time.Second
	reachMost = 128 << 20
)

type wanted struct {
	Machine string `json:"machine,omitempty"` // empty: the one that is asked
	Tool    string `json:"tool"`
	Args    string `json:"args"`
}

type did struct {
	Here    bool   `json:"here,omitempty"` // it is the asker's own machine: do it there
	Result  string `json:"result,omitempty"`
	Receipt string `json:"receipt,omitempty"`
	File    string `json:"file,omitempty"` // a file to give the user, by name
	Data    []byte `json:"data,omitempty"`
}

func (s reach) do(ctx context.Context, w wanted) (did, error) {
	switch {
	case w.Machine == "":
		return s.here(ctx, w), nil
	case strings.EqualFold(w.Machine, s.self), strings.EqualFold(w.Machine, "local"):
		return did{Here: true}, nil
	}
	known := []string{s.self}
	if s.group != nil {
		for _, m := range s.group.Others(ctx) {
			if strings.EqualFold(m.Name, w.Machine) {
				w.Machine = ""
				d, err := askToDo(ctx, m, w)
				if err != nil {
					err = fmt.Errorf("%s did not do it: %w", m.Name, err)
				}
				return d, err
			}
			known = append(known, m.Name)
		}
	}
	return did{}, fmt.Errorf("nothing was done: %s is off, asleep or not one of their own computers. On now: %s", w.Machine, strings.Join(known, ", "))
}

func (s reach) here(ctx context.Context, w wanted) (d did) {
	ts := *s.tools()
	ts.Reach = nil
	ts.Send = func(_ context.Context, path string) error {
		info, err := os.Stat(path)
		switch {
		case err != nil:
			return err
		case !info.Mode().IsRegular():
			return errors.New("only a file can be sent")
		case info.Size() > reachMost/2:
			return errors.New("the file is too large to send")
		}
		d.File = filepath.Base(path)
		d.Data, err = os.ReadFile(path)
		return err
	}
	if w.Tool == "code_sessions" { // the open terminals and projects here
		d.Result, d.Receipt = (&fleet.Coordinator{Sessions: localSessions()}).Execute(ctx, w.Tool, w.Args)
		return d
	}
	if !ts.CanHandle(w.Tool) {
		d.Result, d.Receipt = `{"error":"that computer cannot do this"}`, "unknown tool "+w.Tool
		return d
	}
	d.Result, d.Receipt = ts.Execute(ctx, w.Tool, w.Args)
	return d
}

func localSessions() *fleet.SessionBridge {
	sb := fleet.NewSessionBridge(voiceDir(), localProjects)
	sb.Alive = pidAlive
	return sb
}

// ServeHTTP is for this machine's voice, and for the user's other machines.
func (s reach) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	mine := net.ParseIP(host).IsLoopback()
	if !mine && (s.group == nil || !s.group.Allow(r)) {
		http.Error(w, "only the user's own machines may ask", http.StatusForbidden)
		return
	}
	var in wanted
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	d, err := s.do(r.Context(), in)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(d)
}

func askToDo(ctx context.Context, m together.Machine, w wanted) (d did, err error) {
	ctx, cancel := context.WithTimeout(ctx, reachWait)
	defer cancel()
	body, _ := json.Marshal(w)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(m.BaseURL, "/")+reachPath, bytes.NewReader(body))
	if err != nil {
		return d, err
	}
	req.Header.Set("Content-Type", "application/json")
	if m.Token != "" {
		req.Header.Set("Authorization", "Bearer "+m.Token)
	}
	res, err := netx.NewClient(netx.Options{Transport: netx.Machines}).Do(req)
	if err != nil {
		return d, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return d, json.NewDecoder(io.LimitReader(res.Body, 2*reachMost)).Decode(&d)
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return d, errors.New("its Axon is too old for this")
	}
	why, _ := io.ReadAll(io.LimitReader(res.Body, 1000))
	return d, errors.New(strings.TrimSpace(string(why)))
}

// reachFrom does a desk tool where the user means: at the machine they named,
// or else the one they were at last. It is false when that is this one.
func (j *voiceHub) reachFrom(ctx context.Context, machine, tool, args string) (string, string, bool) {
	if machine = strings.TrimSpace(machine); machine == "" {
		machine = j.inFront().Machine
	}
	if machine == "" {
		return "", "", false
	}
	do := j.reach
	if do == nil { // the voice: its machine's service knows the others
		do = func(ctx context.Context, w wanted) (did, error) {
			return askToDo(ctx, together.Machine{BaseURL: localControlClient().BaseURL}, w)
		}
	}
	d, err := do(ctx, wanted{Machine: machine, Tool: tool, Args: args})
	if err == nil && d.Here {
		return "", "", false
	}
	if err == nil && d.File != "" {
		err = j.handOver(ctx, d)
	}
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		return string(b), tool + " at " + machine + " FAILED: " + err.Error(), true
	}
	return d.Result, d.Receipt + " (at " + machine + ")", true
}

// handOver gives the user a file that came from another machine.
func (j *voiceHub) handOver(ctx context.Context, d did) error {
	send := j.deskTools.Send
	if send == nil {
		return errors.New("the user is not on their phone")
	}
	dir, err := os.MkdirTemp("", "axon-file-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, filepath.Base(d.File))
	if err := os.WriteFile(path, d.Data, 0o600); err != nil {
		return err
	}
	return send(ctx, path)
}
