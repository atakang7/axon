package voice

import (
	"context"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/feedback"
	"github.com/atakang7/axon/v2/voice/desk"
)

// This file is the voice plugin of internal/feedback: it speaks news while the
// user is at the computer. Their answer goes through the board_cards tool.

const (
	userAway = 5 * time.Minute // untouched for this long: nobody is listening
	newsLate = 6 * time.Hour   // older than this when they return: not worth saying
)

var presenceEvery = 2 * time.Second

func localFeedback() feedback.Client {
	return feedback.Client{BaseURL: localControlClient().BaseURL}
}

type newsSource interface {
	Listen(ctx context.Context, each func(feedback.News))
	Claim(ctx context.Context, id int64) bool
}

// newsDesk is what the plugin needs from the computer.
type newsDesk interface {
	Present() bool
	Open(url string)
}

type userDesktop struct{}

func (userDesktop) Present() bool {
	idle, err := desk.NewPlatformDesktop().IdleFor()
	return err != nil || idle < userAway // unknown counts as here
}

func (userDesktop) Open(url string) { _ = desk.NewPlatformDesktop().OpenTarget(url) }

// tellNews speaks each piece of news once the user is there, and opens a
// result's page the first time it can be seen.
func (j *voiceHub) tellNews(ctx context.Context, src newsSource, d newsDesk) {
	opened := map[string]bool{}
	src.Listen(ctx, func(n feedback.News) {
		if loadVoicePrefs().NotificationsMuted || j.ctl == nil {
			return
		}
		for !d.Present() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(presenceEvery):
			}
		}
		if time.Since(n.At) > newsLate {
			return
		}
		show := n.URL != "" && !opened[n.URL]
		opened[n.URL] = true
		j.ctl.post(vevent{kind: evSpeak, text: n.Line, claim: func() bool {
			if !src.Claim(ctx, n.ID) {
				return false
			}
			j.remember("Axon Voice: " + n.Line)
			if show {
				d.Open(n.URL)
			}
			return true
		}})
	})
}

// TimerLine is what a finished timer says.
func TimerLine(label string) string {
	return timerLine(label)
}

// timerLine is what a finished timer says.
func timerLine(label string) string {
	if label = strings.TrimSpace(label); label == "" || strings.EqualFold(label, "timer") {
		return "Your timer is done."
	}
	return "Time's up: " + label + "."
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
