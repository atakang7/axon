package voice

import (
	"context"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/voice/desk"
)

// This file listens to ACP control-plane events (finished turns, errors, and
// timers) and speaks them while the user is at the computer.

const (
	userAway = 5 * time.Minute // untouched for this long: nobody is listening
	newsLate = 6 * time.Hour   // older than this when they return: not worth saying
)

var presenceEvery = 2 * time.Second

// newsDesk is what the announcer needs from the computer.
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

// tellNews speaks finished jobs, errors, and timers from the ACP event stream
// once the user is at the computer.
func (j *voiceHub) tellNews(ctx context.Context, cp control.ControlPlane, d newsDesk) {
	for ctx.Err() == nil {
		sctx, cancel := context.WithCancel(ctx)
		events, err := cp.Subscribe(sctx)
		if err == nil {
			for ev := range events {
				line := eventLine(ev)
				if line == "" || loadVoicePrefs().NotificationsMuted || j.ctl == nil {
					continue
				}
				for !d.Present() {
					select {
					case <-ctx.Done():
						cancel()
						return
					case <-time.After(presenceEvery):
					}
				}
				if !ev.At.IsZero() && time.Since(ev.At) > newsLate {
					continue
				}
				j.ctl.post(vevent{kind: evSpeak, text: line, claim: func() bool {
					j.remember("Axon Voice: " + line)
					return true
				}})
			}
		}
		cancel()
		select {
		case <-ctx.Done():
		case <-time.After(presenceEvery):
		}
	}
}

func eventLine(ev control.FleetEvent) string {
	s := strings.TrimSpace(ev.Summary)
	if s == "" {
		return ""
	}
	switch ev.Kind {
	case control.EventTimerDone:
		return s
	case control.EventTurnDone:
		if ev.Detail != "" {
			return ev.Detail + ": " + s
		}
		return s
	case control.EventAgentError:
		return "It stopped: " + s
	default:
		return ""
	}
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
