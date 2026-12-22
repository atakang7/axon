package feedback

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// Mesh is Work across this machine and every other one it can reach.
type Mesh struct {
	Manager *control.Manager
	// Quiet marks agents whose results are not for the user, such as the
	// rounds of work still being checked. Optional.
	Quiet func(agentID string) bool
}

func (m Mesh) Cards(ctx context.Context) []control.WorkCard {
	return m.Manager.MeshOverview(ctx, false).Cards
}

func (m Mesh) Focused() (control.WorkCard, time.Time, bool) {
	c, ok := m.Manager.FocusedCard()
	return c, m.Manager.FocusedAt(), ok
}

func (m Mesh) Reply(ctx context.Context, machine, cardID string, r control.CardReply) (control.WorkCard, error) {
	if cli, ok := m.Manager.ResolvePeerClient(ctx, machine); ok {
		return cli.ReplyCard(ctx, cardID, r)
	}
	return m.Manager.ReplyCard(ctx, cardID, r)
}

var (
	peersEvery = 30 * time.Second // how often new machines are looked for
	retryEvery = 2 * time.Second  // how soon a lost machine is tried again
)

// Follow tells the router about every result on every machine until ctx ends.
func (m Mesh) Follow(ctx context.Context, r *Router) {
	var wg sync.WaitGroup
	follow := func(cp control.ControlPlane, machine string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.followOne(ctx, r, cp, machine)
		}()
	}
	follow(m.Manager, m.Manager.Machine())
	known := map[string]bool{}
	for {
		for _, p := range m.Manager.Peers(ctx) {
			key := strings.ToLower(p.Name)
			if p.Local || p.BaseURL == "" || known[key] {
				continue
			}
			known[key] = true
			follow(&control.HTTPClient{BaseURL: p.BaseURL, Token: p.Token}, p.Name)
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
func (m Mesh) followOne(ctx context.Context, r *Router, cp control.ControlPlane, machine string) {
	var since time.Time // by that machine's clock
	started := cp == control.ControlPlane(m.Manager)
	if started { // what happened here before anybody listened is still news
		since = m.Manager.Born()
	}
	sweep := func() {
		cards, err := cp.ListCards(ctx, false)
		if err != nil {
			return
		}
		last := since
		for i := len(cards) - 1; i >= 0; i-- { // oldest first
			c := cards[i]
			if !c.CreatedAt.After(since) {
				continue
			}
			last = c.CreatedAt
			if !started || (m.Quiet != nil && c.CycleID == "" && m.Quiet(c.AgentID)) {
				continue
			}
			c.Machine = machine // the name it is reached by
			r.Tell(c)
		}
		since, started = last, true
	}
	failed := map[string]string{} // by agent, the failure last seen
	fail := func(a control.AgentState, tell bool) {
		key := fmt.Sprint(a.Turn, a.LastError)
		if failed[a.ID] != key && tell && (m.Quiet == nil || !m.Quiet(a.ID)) {
			r.Tell(trouble(machine, a))
		}
		failed[a.ID] = key
	}
	// missed finds the agents that failed while nobody was listening.
	missed := func(tell bool) {
		agents, _ := cp.List(ctx)
		for _, a := range agents {
			if a.Status == control.StatusError {
				fail(a, tell)
			}
		}
	}
	for ctx.Err() == nil {
		sctx, cancel := context.WithCancel(ctx)
		if events, err := cp.Subscribe(sctx); err == nil {
			known := started // what failed before the first look is old
			sweep()
			missed(known)
			for ev := range events {
				switch ev.Kind {
				case control.EventCardPublished:
					sweep()
				case control.EventAgentError:
					a, _ := cp.Get(ctx, ev.AgentID)
					if a.Status != control.StatusError { // it has gone on to what was waiting
						a.ID, a.LastError = ev.AgentID, ev.Summary
					}
					fail(a, true)
				}
			}
		}
		cancel()
		select {
		case <-ctx.Done():
		case <-time.After(retryEvery):
		}
	}
}

// trouble is news about an agent that could not finish.
func trouble(machine string, a control.AgentState) control.WorkCard {
	why := []rune(a.LastError)
	if len(why) > 200 {
		why = append(why[:200], '…')
	}
	return control.WorkCard{Kind: control.CardError, Machine: machine, AgentID: a.ID, Headline: "It stopped: " + string(why),
		Project: a.Project, Cwd: a.Cwd, Runner: a.Runner}
}
