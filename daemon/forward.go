package daemon

import (
	"context"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// This file is the one road out of the machine: its agents ask here, and the
// daemon carries the call to the other machine, signed with the agent's name.
// That machine's own rules then decide, as if the agent had called it.

// near is what the daemon knows of the machines around it.
type near struct {
	again chan struct{} // a machine nobody knew checked in

	looking sync.Mutex // one look around at a time
	envs    *client.Envs

	mu    sync.Mutex
	list  []client.Status
	at    time.Time
	roads map[node.PeerIdentity]http.RoundTripper
}

// nearFor outlives one checkIn round, so an agent is answered from memory.
const nearFor = envCheckInEvery + time.Minute

func (n *near) start(e *client.Envs) {
	n.looking.Lock()
	n.envs = e
	n.looking.Unlock()
}

func (n *near) lookAgain() {
	select {
	case n.again <- struct{}{}:
	default: // nobody listens, or a look is already due
	}
}

// look goes around the network once and remembers who answered.
func (d *Daemon) look(ctx context.Context) []client.Status {
	d.near.looking.Lock()
	defer d.near.looking.Unlock()
	if d.near.envs == nil {
		d.near.envs = &client.Envs{Keys: d.Keys, Addrs: client.Configured()}
	}
	list := d.near.envs.Discover(ctx)
	list = slices.DeleteFunc(list, func(st client.Status) bool { return st.Name == d.Name })
	if ctx.Err() != nil {
		return list // cut short, so not the whole picture
	}
	d.near.mu.Lock()
	d.near.list, d.near.at = list, time.Now()
	d.near.mu.Unlock()
	return list
}

// machines are the others around; asked for one it cannot use yet, it looks again.
func (d *Daemon) machines(ctx context.Context, usable func(client.Status) bool) []client.Status {
	d.near.mu.Lock()
	list, at := d.near.list, d.near.at
	d.near.mu.Unlock()
	if time.Since(at) > nearFor || usable != nil && !slices.ContainsFunc(list, usable) {
		return d.look(ctx)
	}
	return list
}

func (d *Daemon) handleMachines(w http.ResponseWriter, r *http.Request) {
	if !caller(r.Context()).Local {
		http.Error(w, "only this machine's own programs may ask that", http.StatusForbidden)
		return
	}
	var usable func(client.Status) bool
	if name := r.URL.Query().Get("name"); name != "" && name != d.Name {
		usable = func(st client.Status) bool { return st.Name == name && st.Trusted() && !st.Waiting }
	}
	all := []client.Machine{{Status: d.status(), Trusted: true}}
	for _, st := range d.machines(r.Context(), usable) {
		all = append(all, client.Machine{Status: st, Trusted: st.Trusted()})
	}
	writeJSON(w, all)
}

// carry answers with h, unless the call is for another machine: then it takes
// the call there.
func (d *Daemon) carry(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		addr := r.Header.Get(home.MachineHeader)
		if addr == "" || addr == d.Name {
			h(w, r)
			return
		}
		who := caller(r.Context())
		if !who.Local {
			http.Error(w, "ask that machine yourself", http.StatusForbidden)
			return
		}
		known := func(st client.Status) bool { return (st.Addr == addr || st.Name == addr) && st.Trusted() }
		all := d.machines(r.Context(), known)
		i := slices.IndexFunc(all, known)
		if i < 0 {
			http.Error(w, "no machine you approved answers at "+addr, http.StatusForbidden)
			return
		}
		road, err := d.roadFor(who)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		to, err := url.Parse(trust.URL(all[i].Addr))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d.running.Add(1)
		defer d.running.Add(-1)
		(&httputil.ReverseProxy{
			Transport:     road,
			FlushInterval: -1,
			Rewrite: func(p *httputil.ProxyRequest) {
				p.SetURL(to)
				p.Out.Header.Del(home.MachineHeader)
			},
		}).ServeHTTP(w, r)
	}
}

// roadFor is how the daemon calls others on who's behalf.
func (d *Daemon) roadFor(who node.PeerIdentity) (http.RoundTripper, error) {
	id := node.PeerIdentity{Kind: who.Kind, Subject: who.Subject}
	d.near.mu.Lock()
	defer d.near.mu.Unlock()
	if road, ok := d.near.roads[id]; ok {
		return road, nil
	}
	keys := d.Keys
	if who.Kind != key.Machine {
		as, err := d.Keys.As(who.Kind, who.Subject)
		if err != nil {
			return nil, err
		}
		keys = as
	}
	if d.near.roads == nil {
		d.near.roads = map[node.PeerIdentity]http.RoundTripper{}
	}
	road := keys.Client(0).Transport
	d.near.roads[id] = road
	return road, nil
}

// handleDatabase lets this machine's agents use the database without holding
// its password.
func (d *Daemon) handleDatabase(w http.ResponseWriter, r *http.Request) {
	if !caller(r.Context()).Local {
		http.Error(w, "only this machine's own programs may use its database", http.StatusForbidden)
		return
	}
	if d.StateStore == nil {
		http.Error(w, "no database here", http.StatusNotFound)
		return
	}
	db := d.StateStore.DB
	to, err := url.Parse(strings.TrimRight(db.URL, "/") + "/")
	if err != nil {
		http.Error(w, "the database's address is wrong", http.StatusInternalServerError)
		return
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		to := *to
		to.RawQuery = p.In.URL.RawQuery
		p.Out.URL, p.Out.Host = &to, ""
		db.SignIn(p.Out)
	}}
	if db.Client != nil {
		proxy.Transport = db.Client.Transport
	}
	proxy.ServeHTTP(w, r)
}
