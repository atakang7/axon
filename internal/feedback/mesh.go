package feedback

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// Mesh is Work across this machine and every other one it can reach.
type Mesh struct {
	Manager *control.Manager
}

func (m Mesh) Cards(ctx context.Context) []control.WorkCard {
	return m.Manager.MeshOverview(ctx, false).Cards
}

func (m Mesh) Focused() (control.WorkCard, time.Time, bool) {
	c, ok := m.Manager.FocusedCard()
	return c, m.Manager.FocusedAt(), ok
}

func (m Mesh) Reply(ctx context.Context, machine, cardID string, r control.CardReply) (control.WorkCard, error) {
	cli, ok := m.Manager.ResolvePeerClient(ctx, machine)
	if !ok {
		if m.here(ctx, machine, cardID) {
			return m.Manager.ReplyCard(ctx, cardID, r)
		}
		return control.WorkCard{}, &AwayError{Machine: machine, Err: control.ErrNotFound}
	}
	// A machine that is off gives no answer at all, for minutes.
	look, stop := context.WithTimeout(ctx, reachIn)
	_, err := cli.List(look)
	stop()
	if control.Unanswered(err) {
		return control.WorkCard{}, &AwayError{Machine: machine, Err: err}
	}
	got, err := cli.ReplyCard(ctx, cardID, r)
	if control.Unanswered(err) {
		return control.WorkCard{}, &AwayError{Machine: machine, Err: err}
	}
	return got, err
}

// here is whether the result is this machine's own. Every machine counts its
// results from one, so the number alone says nothing.
func (m Mesh) here(ctx context.Context, machine, cardID string) bool {
	if machine == "" || strings.EqualFold(machine, "local") || strings.EqualFold(machine, m.Manager.Machine()) {
		return true
	}
	cards, _ := m.Manager.ListCards(ctx, false)
	return slices.ContainsFunc(cards, func(c control.WorkCard) bool {
		return c.ID == cardID && strings.EqualFold(c.Machine, machine)
	})
}

var (
	peersEvery = 30 * time.Second // how often new machines are looked for
	reachIn    = 5 * time.Second  // how long a machine has to say it is there
	retryEvery = 2 * time.Second  // how soon a lost machine is tried again
	lostAfter  = 5 * time.Minute  // how long a machine can be gone before its unfinished work is news
)

// Follow tells the router about every result on every machine until ctx ends.
func (m Mesh) Follow(ctx context.Context, r *Router) {
	var wg sync.WaitGroup // all of it has ended when Follow returns
	follow := func(cp control.ControlPlane, machine string) {
		wg.Go(func() { m.followOne(ctx, r, cp, machine, &wg) })
	}
	follow(m.Manager, m.Manager.Machine())
	wg.Go(func() {
		m.Manager.RunDue(ctx, func(w control.NotTaken) { r.notStarted("It is time", w) })
	})
	known := map[string]bool{}
	for {
		wg.Go(func() { r.passOnAll(ctx) }) // a short absence can go unseen
		for _, p := range m.Manager.Peers(ctx) {
			key := strings.ToLower(p.Name)
			if p.Local || p.BaseURL == "" {
				continue
			}
			cp := &control.HTTPClient{BaseURL: p.BaseURL, Token: p.Token}
			if known[key] {
				wg.Go(func() { m.back(ctx, r, cp, p.Name) })
				continue
			}
			known[key] = true
			follow(cp, p.Name)
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-time.After(peersEvery):
		}
	}
}

// followOne reads a machine's results. An event only says that there is
// something to read, so one lost on the way costs nothing.
func (m Mesh) followOne(ctx context.Context, r *Router, cp control.ControlPlane, machine string, wg *sync.WaitGroup) {
	since := r.since(machine) // by that machine's clock
	if since.IsZero() && cp == control.ControlPlane(m.Manager) {
		since = m.Manager.Born() // what happened here before anybody listened is still news
	}
	started := !since.IsZero()
	// read holds the results of the very moment since: a clock can be so coarse
	// that another one comes in the same moment, after the look.
	read := map[string]bool{}
	sweep := func() {
		cards, err := cp.ListCards(ctx, false)
		if err != nil {
			return
		}
		last := since
		for i := len(cards) - 1; i >= 0; i-- { // oldest first
			c := cards[i]
			if c.CreatedAt.Before(since) || c.CreatedAt.Equal(since) && read[c.ID] {
				continue
			}
			if c.CreatedAt.After(last) {
				last = c.CreatedAt
				clear(read)
			}
			read[c.ID] = true
			if !started || c.Status == control.CardRound {
				continue
			}
			c.Machine = machine // the name it is reached by
			r.Tell(c)
		}
		since, started = last, true
	}
	var busy []control.AgentState // what was being worked on there when it was last heard
	look := func() {
		if agents, err := cp.List(ctx); err == nil {
			busy = slices.DeleteFunc(agents, func(a control.AgentState) bool {
				return a.Kind != "" || a.Status != control.StatusWorking
			})
		}
	}
	var gone time.Duration
	for ctx.Err() == nil {
		tried := time.Now()
		sctx, cancel := context.WithCancel(ctx)
		if events, err := cp.Subscribe(sctx); err == nil {
			sweep()
			look()
			gone = 0
			wg.Go(func() {
				r.passOn(ctx, machine)
				r.whenFree(ctx, machine)
			})
			wg.Go(func() { m.back(ctx, r, cp, machine) })
			for ev := range events {
				switch ev.Kind {
				case control.EventCardPublished:
					sweep()
				}
				switch ev.Kind {
				case control.EventTurnStarted, control.EventTurnDone, control.EventAgentError, control.EventAgentStopped:
					look()
				}
				switch ev.Kind {
				case control.EventAgentFree, control.EventAgentStopped, control.EventCardPublished:
					wg.Go(func() { r.whenFree(ctx, machine) })
				}
			}
			tried = time.Now()
		}
		cancel()
		select {
		case <-ctx.Done():
		case <-time.After(retryEvery):
		}
		// Counted by tries: while this machine sleeps, nobody else is gone.
		gone += min(time.Since(tried), time.Minute)
		if gone >= lostAfter && len(busy) > 0 && ctx.Err() == nil {
			r.Tell(lost(machine, busy))
			busy = nil // once is enough
		}
	}
}

// back hands a machine that answers the work that waited for it. That is not
// announced: its result will be. Work it does not take is.
func (m Mesh) back(ctx context.Context, r *Router, cp control.ControlPlane, machine string) {
	there, ok := cp.(*control.HTTPClient)
	if !ok || m.Manager == nil {
		return
	}
	for _, w := range m.Manager.Back(ctx, machine, there) {
		r.notStarted(machine+" is back", w)
	}
}

// lost is news about work on a machine that can no longer be reached. Whether
// it goes on there is not known, so it does not say.
func lost(machine string, busy []control.AgentState) control.WorkCard {
	a := busy[0]
	what := cmp.Or(a.Project, a.Name, "your work")
	if n := len(busy) - 1; n > 0 {
		what += fmt.Sprintf(" and %d more", n)
	}
	return control.WorkCard{Kind: control.CardError, Machine: machine, AgentID: a.ID, Project: a.Project, Cwd: a.Cwd, Runner: a.Runner,
		Headline: fmt.Sprintf("I can't reach %s. It was still working on %s", machine, what)}
}
