package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/netx"
	"github.com/atakang7/axon/v2/internal/timers"
)

// This file is the voice plugin of internal/feedback: it speaks news while the
// user is at the computer. Their answer goes through the board_cards tool.

const (
	userAway  = 5 * time.Minute // untouched for this long: nobody is listening
	longAfter = time.Hour       // from here on they hear when it was due
)

var presenceEvery = 2 * time.Second

func localFeedback() feedback.Client {
	return feedback.Client{BaseURL: localControlClient().BaseURL}
}

type newsSource interface {
	Listen(ctx context.Context, each func(feedback.News))
	Hold(ctx context.Context, id int64) bool
	Told(id int64, reached bool)
}

// newsDesk is what the plugin needs from the computer.
type newsDesk interface {
	Present() bool
	Open(url string)
}

type userDesktop struct{}

func (userDesktop) Present() bool {
	idle, err := desk.NewPlatformDesktop().IdleFor()
	if err == nil && idle >= userAway {
		return false
	}
	// The daemon knows whether they are at another of their machines instead.
	ctx, cancel := context.WithTimeout(context.Background(), 2*handWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, localControlClient().BaseURL+"/v1/hand/here", nil)
	if err != nil {
		return true
	}
	res, err := netx.NewClient(netx.Options{Transport: netx.Machines}).Do(req)
	if err != nil {
		return true
	}
	res.Body.Close()
	return res.StatusCode != http.StatusConflict
}

func (userDesktop) Open(url string) { _ = desk.NewPlatformDesktop().OpenTarget(url) }

// tellNews speaks each piece of news once the user is there, and opens a
// result's page the first time it can be seen.
func (j *voiceHub) tellNews(ctx context.Context, src newsSource, d newsDesk) {
	var opened sync.Map
	src.Listen(ctx, func(n feedback.News) {
		if j.ctl == nil {
			return
		}
		for !d.Present() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(presenceEvery):
			}
		}
		age := time.Since(n.At)
		if age > feedback.StillNews && !n.Asked {
			return
		}
		if n.Asked && age > longAfter && !strings.Contains(n.Line, n.At.Local().Format("15:04")) {
			n.Line += " That was " + timers.When(n.At, time.Now()) + "."
		}
		page := func(open bool) bool {
			if _, seen := opened.Load(n.URL); seen || n.URL == "" {
				return false
			}
			if open {
				opened.Store(n.URL, true)
				d.Open(n.URL)
			}
			return true
		}
		done := n.Project
		if n.Question || n.Trouble || n.Asked || n.Answer {
			done = ""
		}
		var held atomic.Bool
		told := func(reached bool) {
			if held.CompareAndSwap(true, false) {
				src.Told(n.ID, reached)
			}
		}
		j.ctl.post(vevent{kind: evSpeak, text: n.Line, page: page, done: done, told: told, claim: func() bool {
			if !src.Hold(ctx, n.ID) {
				return false
			}
			held.Store(true)
			return true
		}})
	})
}

// watchWorking reports how many agents work, whenever that changes.
func watchWorking(ctx context.Context, cp control.ControlPlane, show func(int)) {
	last := 0
	count := func() {
		agents, err := cp.List(ctx)
		n := 0
		for _, a := range agents {
			if a.Status == control.StatusWorking {
				n++
			}
		}
		if err == nil && n != last {
			last = n
			show(n)
		}
	}
	for ctx.Err() == nil {
		sctx, cancel := context.WithCancel(ctx)
		if events, err := cp.Subscribe(sctx); err == nil {
			count()
			for ev := range events {
				switch ev.Kind {
				case control.EventAgentStarted, control.EventTurnStarted, control.EventTurnDone, control.EventAgentError, control.EventAgentStopped:
					count()
				}
			}
		}
		cancel()
		if last != 0 { // the daemon went away, and its agents with it
			last = 0
			show(0)
		}
		select {
		case <-ctx.Done():
		case <-time.After(presenceEvery):
		}
	}
}
