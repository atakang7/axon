package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/push"
)

// callGrace is how long the computer has to tell the news first.
var callGrace = time.Minute

// callTurn is how often it is checked which machine calls.
var callTurn = 5 * time.Second

// remoteNews is the news for a place away from the computer. It counts those
// places, so they don't take each other for somebody at the computer.
type remoteNews struct {
	feedback.Local
	places *atomic.Int32
}

func (n remoteNews) Listen(ctx context.Context, each func(feedback.News)) {
	n.places.Add(1)
	defer n.places.Add(-1)
	n.Local.Listen(ctx, each)
}

// phoneCaller tells the user's phones the news they did not get at a computer.
type phoneCaller struct {
	phones *push.Devices
	added  <-chan struct{} // looks again at once
	news   remoteNews
	away   func() bool
	// mine says whether this machine calls now, given the phones' home. Nil
	// when there are no other machines.
	mine func(home string) bool
	// at is this machine's address for the user's phone, "" when it has none.
	at      func(context.Context) string
	serving atomic.Bool
	ring    feedback.Ring
}

func (c *phoneCaller) turn() bool {
	home, any := c.phones.Home()
	return any && (c.mine == nil || c.mine(home))
}

// Run listens to the news only while there is a phone and it is this machine's
// turn.
func (c *phoneCaller) Run(ctx context.Context) {
	var working sync.WaitGroup
	defer working.Wait()
	for ctx.Err() == nil {
		if !c.turn() {
			select {
			case <-ctx.Done():
			case <-c.added:
			case <-time.After(callTurn):
			}
			continue
		}
		turn, over := context.WithCancel(ctx)
		c.serving.Store(true)
		working.Go(func() {
			defer over()
			for c.turn() {
				select {
				case <-turn.Done():
					return
				case <-time.After(callTurn):
				}
			}
		})
		c.news.Listen(turn, func(n feedback.News) { working.Go(func() { c.tell(ctx, turn, n) }) })
		over()
		c.serving.Store(false)
	}
}

func (c *phoneCaller) tell(ctx, turn context.Context, n feedback.News) {
	for end := time.Now().Add(callGrace); !c.away() && time.Now().Before(end); {
		select {
		case <-turn.Done():
			return // the machine that calls now tells it
		case <-time.After(callGrace / 30):
		}
	}
	if turn.Err() != nil || !c.turn() || !c.news.Claim(ctx, n.ID) {
		return
	}
	title := "Axon"
	if n.Project != "" {
		title = n.Project
	}
	sounds := c.ring.Sounds(n, time.Now())
	m := push.Message{Title: title, Body: n.Line, Open: "/board", Silent: !sounds}
	if c.at != nil {
		if at := c.at(ctx); at != "" {
			m.Caller = at + "/board"
		}
	}
	reached := c.phones.Send(ctx, m)
	if !reached {
		if sounds {
			c.ring.Missed()
		}
		select {
		case <-ctx.Done():
		case <-time.After(callTurn):
		}
	}
	c.news.Told(n.ID, reached)
}
