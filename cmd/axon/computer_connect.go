package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/node"
	"github.com/atakang7/axon/v2/internal/private"
)

// Two computers become one Axon by themselves once both are on the user's
// private network and both have Axon. This walks the user there: it looks how
// far they are and says only the next step.

var (
	joinEvery = 3 * time.Second
	joinLimit = 30 * time.Minute
)

// joiner is what connecting a computer needs to see and do.
type joiner struct {
	own   func(context.Context) (node.Own, error)
	axons func() map[string]string // names of the machines with Axon, by IP
	open  func(string) error
}

// step is where the user is: what to tell them, a page that helps, and
// whether they are there.
type step struct {
	line, page string
	done       bool
}

func (j joiner) look(ctx context.Context) step {
	own, err := j.own(ctx)
	if err != nil || !own.Ready {
		return step{line: own.Next, page: own.Page}
	}
	axons := j.axons()
	without := ""
	for _, d := range own.Devices {
		if d.Phone {
			continue
		}
		for _, ip := range d.IPs {
			if name := axons[ip]; name != "" {
				return step{line: name + " is connected. It's one Axon now: say something on either, and both know.", done: true}
			}
		}
		if d.Online && without == "" {
			without = d.Name
		}
	}
	if without != "" {
		return step{line: fmt.Sprintf("I see %s, but no Axon on it yet. Install Axon there, the way you did here.", without)}
	}
	return step{line: own.Next, page: own.Page}
}

// walk says each next step once, until the computers are connected or ctx
// ends. first was said already.
func (j joiner) walk(ctx context.Context, first step, say func(string)) {
	for at := first; !at.done; {
		select {
		case <-ctx.Done():
			return
		case <-time.After(joinEvery):
		}
		next := j.look(ctx)
		if ctx.Err() != nil || next.line == at.line {
			continue
		}
		if next.page != "" && next.page != at.page {
			_ = j.open(next.page)
		}
		say(next.line)
		at = next
	}
}

// connectComputer is "connect my other computer", said at this one.
func (j *voiceHub) connectComputer() string {
	w := newJoiner(j.deskTools.Desktop)
	ctx, cancel := context.WithTimeout(context.Background(), joinLimit)
	first := w.look(ctx)
	if first.page != "" {
		if w.open(first.page) == nil {
			first.line += " The page is open."
		} else {
			first.line += " It is at " + first.page + "."
		}
	}
	if first.done || !j.joining.CompareAndSwap(false, true) {
		cancel()
		return first.line
	}
	go func() {
		defer j.joining.Store(false)
		defer cancel()
		w.walk(ctx, first, j.say)
	}()
	return first.line + " I'll tell you what comes next."
}

func ownNetwork(ctx context.Context) (node.Own, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return private.Net.Own(ctx)
}

func newJoiner(d desk.DesktopController) joiner {
	return joiner{
		own: ownNetwork,
		axons: func() map[string]string {
			out := map[string]string{}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			peers, _ := localControlClient().Peers(ctx)
			for _, p := range peers {
				if u, err := url.Parse(p.BaseURL); err == nil && u.Hostname() != "" {
					out[u.Hostname()] = p.Name
				}
			}
			return out
		},
		open: func(page string) error {
			if d == nil {
				return errors.New("no desktop")
			}
			return d.OpenTarget(page)
		},
	}
}
