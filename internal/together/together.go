// Package together makes the user's own machines one Axon: what one of them
// knows, the others know a few seconds later, and when one is switched off
// another does its part.
//
// Each machine asks the others for what they have and merges it into its own.
// Nobody is in charge and there is no server. A machine that was off catches
// up when it is back.
package together

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

// Machine is another one of the user's.
type Machine struct {
	Name, BaseURL, Token string
}

// Get asks the machine for something; no answer to give is an error too.
func (m Machine) Get(ctx context.Context, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(m.BaseURL, "/")+path, nil)
	if err != nil {
		return err
	}
	if m.Token != "" {
		req.Header.Set("Authorization", "Bearer "+m.Token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", m.Name, res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, biggest)).Decode(into)
}

type Group struct {
	Self  string
	Known *stream.Stream // what this machine shares
	// Others finds the user's other machines that can be reached now.
	Others func(ctx context.Context) []Machine
	// Allow says whether a caller is one of the user's own machines.
	Allow func(r *http.Request) bool
	// Busy says which jobs this machine does right now.
	Busy func() []string
	// Steady is how well this machine can be counted on to be on, from 1 up.
	Steady func() int

	mu     sync.Mutex
	others map[string]*other
	round  bool // all others were asked at least once
	did    map[string]time.Time
}

type other struct {
	Machine
	seen time.Time
	tag  string
	// Unanswered questions since it was last heard: when the first and the
	// latest were asked. Silence alone proves nothing: it is this machine that
	// was asleep, or too busy to ask.
	first, last time.Time
	doing
}

type doing struct {
	Jobs   []string `json:"jobs,omitempty"`
	Steady int      `json:"steady,omitempty"` // 0 from an older Axon
}

type packet struct {
	Name  string          `json:"name"`
	Known json.RawMessage `json:"known,omitempty"`
	doing
}

var (
	Every = 5 * time.Second  // how often the others are asked
	Gone  = 20 * time.Second // no answer for this long, however often asked: it is off
	wait  = 4 * time.Second
)

const biggest = 4 << 20

// Run keeps this machine and the others alike until ctx ends.
func (g *Group) Run(ctx context.Context) {
	for ctx.Err() == nil {
		g.meet(ctx)
		select {
		case <-ctx.Done():
		case <-time.After(Every):
		}
	}
}

func (g *Group) meet(ctx context.Context) {
	g.steady() // counts the time
	found := g.Others(ctx)
	g.mu.Lock()
	if g.others == nil {
		g.others, g.did = map[string]*other{}, map[string]time.Time{}
	}
	for _, m := range found {
		if m.Name == "" || m.BaseURL == "" || strings.EqualFold(m.Name, g.Self) {
			continue
		}
		k := strings.ToLower(m.Name)
		if o := g.others[k]; o != nil {
			o.Machine = m
		} else {
			g.others[k] = &other{Machine: m}
		}
	}
	all := make([]*other, 0, len(g.others)) // those that are off are asked too: they may be back
	for _, o := range g.others {
		all = append(all, o)
	}
	g.mu.Unlock()
	var wg sync.WaitGroup
	for _, o := range all {
		wg.Go(func() { g.ask(ctx, o) })
	}
	wg.Wait()
	g.mu.Lock()
	g.round = true
	g.mu.Unlock()
}

func (g *Group) ask(ctx context.Context, o *other) {
	asked := time.Now()
	g.mu.Lock()
	m, tag, seen := o.Machine, o.tag, o.seen
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if !o.seen.Equal(seen) {
			return
		}
		if o.last = asked; o.first.IsZero() {
			o.first = asked
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(m.BaseURL, "/")+"/v1/together", nil)
	if err != nil {
		return
	}
	if m.Token != "" {
		req.Header.Set("Authorization", "Bearer "+m.Token)
	}
	if tag != "" {
		req.Header.Set("If-None-Match", tag)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNotModified:
		g.mu.Lock()
		g.heardLocked(o, o.doing)
		g.mu.Unlock()
		return
	case http.StatusOK:
	default:
		return // an older Axon, or one that does not know us
	}
	var p packet
	if json.NewDecoder(io.LimitReader(res.Body, biggest)).Decode(&p) != nil || !strings.EqualFold(p.Name, m.Name) {
		return
	}
	whole := true
	if p.Known != nil {
		if err := g.Known.Merge(p.Name, p.Known); err != nil {
			whole = false // asked for again next time
			fmt.Fprintf(os.Stderr, "axon env: what %s knows: %v\n", p.Name, err)
		}
	}
	g.mu.Lock()
	o.tag = ""
	if whole {
		o.tag = res.Header.Get("ETag")
	}
	g.heardLocked(o, p.doing)
	g.mu.Unlock()
}

func (g *Group) heardLocked(o *other, d doing) {
	o.seen, o.doing = time.Now(), d
	o.first, o.last = time.Time{}, time.Time{}
	for _, j := range d.Jobs {
		g.did[j] = o.seen
	}
}

// Mine says whether this machine should do a job now. It belongs to its home
// machine; while that is off, to the steadiest of the others. Alike, or with an
// older Axon among them that does not say, the first by name.
//
// Until the others were asked once, the answer is no: one of them may be at it.
func (g *Group) Mine(job, home string) bool {
	steady := g.steady()
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.round {
		return false
	}
	var on []*other
	allSay := steady > 0
	for _, o := range g.others {
		if o.seen.IsZero() || !o.last.IsZero() && o.last.Sub(o.first) >= Gone-Every {
			continue
		}
		on = append(on, o)
		allSay = allSay && o.Steady > 0
	}
	for _, o := range on {
		switch {
		case strings.EqualFold(o.Name, home):
			return false
		case strings.EqualFold(g.Self, home):
		case allSay && o.Steady != steady:
			if o.Steady > steady {
				return false
			}
		case strings.ToLower(o.Name) < strings.ToLower(g.Self):
			return false
		}
		for _, j := range o.Jobs { // it lets go as soon as it sees us
			if j == job {
				return false
			}
		}
	}
	return true
}

// Doing is which jobs a machine does now, and how steadily it is on: 0 when
// that is not known.
func (g *Group) Doing(machine string) (jobs []string, steady int) {
	if strings.EqualFold(machine, g.Self) {
		if g.Busy != nil {
			jobs = g.Busy()
		}
		return jobs, g.steady()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if o := g.others[strings.ToLower(machine)]; o != nil && time.Since(o.seen) < Gone {
		return o.Jobs, o.Steady
	}
	return nil, 0
}

func (g *Group) steady() int {
	if g.Steady == nil {
		return 0
	}
	return g.Steady()
}

// LastDone is when another machine was last seen doing a job, or zero.
func (g *Group) LastDone(job string) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.did[job]
}

// ServeHTTP is GET /v1/together: all this machine shares.
func (g *Group) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if g.Allow == nil || !g.Allow(r) {
		http.Error(w, "only the user's own machines share what Axon knows", http.StatusForbidden)
		return
	}
	p := packet{Name: g.Self}
	if known, err := g.Known.Take(); err == nil {
		p.Known = known
	}
	p.Steady = g.steady()
	if g.Busy != nil {
		p.Jobs = g.Busy()
	}
	data, err := json.Marshal(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(data)
	tag := `"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
