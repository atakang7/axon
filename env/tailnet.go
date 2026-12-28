// Package env is the ground under every agent: which machines the owner has,
// who may call them, and the project folder they all share.
//
// It is a router, not a decision maker, and it knows nothing about agents: no
// other folder of this module may be imported here (see isolation_test.go).
// The design is docs/golden/README.md.
package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

// Machine is one of the owner's machines.
type Machine struct {
	Name   string `json:"name"`
	OS     string `json:"os"`
	Addr   string `json:"addr"` // its Tailscale IP
	Online bool   `json:"online"`
}

// Tailnet answers, from Tailscale's own state, which machines belong to this
// machine's owner. The zero value asks the tailscale command.
type Tailnet struct {
	// StatusJSON returns `tailscale status --json`; tests replace it.
	StatusJSON func(ctx context.Context) ([]byte, error)

	mu   sync.Mutex
	last *netState
	at   time.Time
}

// How long an answer is used. An unknown address asks again sooner, so a
// machine that just joined does not wait.
const (
	netFresh      = 10 * time.Second
	netFreshFloor = time.Second
)

type netPeer struct {
	HostName     string       `json:"HostName"`
	OS           string       `json:"OS"`
	UserID       int64        `json:"UserID"`
	Tags         []string     `json:"Tags"`
	TailscaleIPs []netip.Addr `json:"TailscaleIPs"`
	Online       bool         `json:"Online"`
	ShareeNode   bool         `json:"ShareeNode"` // someone else's device
}

type netState struct {
	BackendState string             `json:"BackendState"`
	Self         *netPeer           `json:"Self"`
	Peer         map[string]netPeer `json:"Peer"`
}

// ErrTagged means Tailscale lists this machine under a tag, not a person, so
// there is no owner to compare callers with.
var ErrTagged = errors.New("this machine is tagged in Tailscale, so it has no owner; remove the tag and sign in as yourself")

// owner is the user this machine is signed in as.
func (s *netState) owner() (int64, error) {
	switch {
	case s.BackendState != "Running" || s.Self == nil:
		return 0, fmt.Errorf("Tailscale is not connected (state %q)", s.BackendState)
	case len(s.Self.Tags) > 0:
		return 0, ErrTagged
	case s.Self.UserID == 0:
		return 0, errors.New("Tailscale does not say who owns this machine")
	}
	return s.Self.UserID, nil
}

// owned reports whether p is a device of the person owner. Tagged devices
// belong to nobody, and Tailscale lists devices shared in by others as peers.
func (p netPeer) owned(owner int64) bool {
	return p.UserID == owner && len(p.Tags) == 0 && !p.ShareeNode
}

func (t *Tailnet) state(ctx context.Context, maxAge time.Duration) (*netState, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last != nil && time.Since(t.at) < maxAge {
		return t.last, nil
	}
	ask := t.StatusJSON
	if ask == nil {
		ask = tailscaleStatus
	}
	raw, err := ask(ctx)
	if err != nil {
		return nil, fmt.Errorf("cannot ask Tailscale: %w", err)
	}
	var s netState
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("cannot read Tailscale's answer: %w", err)
	}
	t.last, t.at = &s, time.Now()
	return t.last, nil
}

// Machines lists the owner's other machines.
func (t *Tailnet) Machines(ctx context.Context) ([]Machine, error) {
	s, err := t.state(ctx, netFresh)
	if err != nil {
		return nil, err
	}
	owner, err := s.owner()
	if err != nil {
		return nil, err
	}
	var out []Machine
	for _, p := range s.Peer {
		if p.owned(owner) && len(p.TailscaleIPs) > 0 {
			out = append(out, Machine{Name: p.HostName, OS: p.OS, Addr: p.TailscaleIPs[0].String(), Online: p.Online})
		}
	}
	return out, nil
}

// Owns reports whether addr is a device of this machine's owner; the error
// says why not. Any doubt is a no.
func (t *Tailnet) Owns(ctx context.Context, addr netip.Addr) error {
	addr = addr.Unmap()
	for _, maxAge := range []time.Duration{netFresh, netFreshFloor} {
		s, err := t.state(ctx, maxAge)
		if err != nil {
			return err
		}
		owner, err := s.owner()
		if err != nil {
			return err
		}
		if s.Self.has(addr) {
			return nil
		}
		for _, p := range s.Peer {
			if p.has(addr) {
				if p.owned(owner) {
					return nil
				}
				return fmt.Errorf("%s is not one of the owner's devices", p.HostName)
			}
		}
	}
	return errors.New("not a device Tailscale knows")
}

func (p netPeer) has(addr netip.Addr) bool {
	for _, ip := range p.TailscaleIPs {
		if ip == addr {
			return true
		}
	}
	return false
}

func tailscaleStatus(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	bin := "tailscale"
	if _, err := exec.LookPath(bin); err != nil && runtime.GOOS == "darwin" {
		// The Mac app does not put its command on PATH.
		if app := "/Applications/Tailscale.app/Contents/MacOS/Tailscale"; fileExists(app) {
			bin = app
		}
	}
	return exec.CommandContext(ctx, bin, "status", "--json").Output()
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
