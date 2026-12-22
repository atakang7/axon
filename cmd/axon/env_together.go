package main

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	axon "github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/private"
	"github.com/atakang7/axon/v2/internal/together"
	"github.com/atakang7/axon/v2/internal/voice"
)

// This file decides which machines are one Axon, and what they share.

const (
	jobPhone  = "phone"  // answering the user's chat
	jobTimers = "timers" // ringing them
	jobCalls  = "calls"  // calling the phones whose page is closed
)

// newTogether is nil when the machines share nothing.
func newTogether(mgr *control.Manager, dossier *persona.UserDossier, router *feedback.Router) *together.Group {
	if s := axon.String("AXON_OWN"); strings.EqualFold(s, "off") || strings.EqualFold(axon.String("AXON_ENVS"), "off") {
		return nil
	}
	own := &ownMachines{}
	return &together.Group{
		Self: mgr.Machine(),
		Parts: map[string]together.Part{
			"memory": voice.LoadCompanionMemory(voiceDir()),
			"known":  dossier,
			"told":   router,
			"stream": known(),
		},
		Others: func(ctx context.Context) []together.Machine {
			var out []together.Machine
			for _, p := range mgr.Peers(ctx) {
				if u, err := url.Parse(p.BaseURL); !p.Local && err == nil && own.has(ctx, u.Host) {
					out = append(out, together.Machine{Name: p.Name, BaseURL: p.BaseURL, Token: p.Token})
				}
			}
			return out
		},
		Allow:  func(r *http.Request) bool { return own.has(r.Context(), r.RemoteAddr) },
		Steady: (&together.Awake{File: filepath.Join(envStateDir(), "awake.json")}).Level,
	}
}

// ownMachines knows the user's own machines: the devices signed in to
// the private network as the same user, and the addresses in AXON_OWN (comma separated).
// Being reachable is not enough: a machine at work, or a stranger's on the
// same Wi-Fi, may answer too, and what is shared is private. A name is not
// enough either: anyone can answer with any name.
type ownMachines struct {
	mu  sync.Mutex
	ips map[string]bool
	at  time.Time
}

const ownFor = time.Minute

func (o *ownMachines) has(ctx context.Context, addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	for _, s := range strings.Split(axon.String("AXON_OWN"), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		if h, _, err := net.SplitHostPort(s); err == nil {
			s = h
		}
		if strings.EqualFold(s, host) {
			return true
		}
	}
	ip := net.ParseIP(host)
	if !private.Net.Has(ip) {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if time.Since(o.at) > ownFor {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if own, err := private.Net.Own(ctx); err == nil {
			o.ips = map[string]bool{}
			for _, d := range own.Devices {
				for _, ip := range d.IPs {
					o.ips[ip] = true
				}
			}
		}
		o.at = time.Now()
	}
	return o.ips[ip.String()]
}
