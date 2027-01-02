package voice

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/view"
)

// This file listens to ACP control-plane events (finished turns, errors, and
// timers) and speaks them while the user is at the computer.

const (
	userAway = 5 * time.Minute // untouched for this long: nobody is listening
	newsLate = 6 * time.Hour   // older than this when they return: not worth saying
)

var presenceEvery = 2 * time.Second

// newsDesk is what the announcer needs from the computer.
type newsDesk interface{ Present() bool }

type userDesktop struct{}

// Present asks this machine whether the keyboard or mouse moved lately.
func (userDesktop) Present() bool {
	body := strings.NewReader(`{"tool":"pc_apps","args":"{\"action\":\"idle\"}"}`)
	resp, err := within(time.Second).Post("https://"+home.Addr()+"/v1/pc-helper", "application/json", body)
	if err != nil {
		return true // unknown counts as here
	}
	defer resp.Body.Close()
	var out struct{ Result string }
	var in struct {
		Idle *float64 `json:"idle_seconds"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || json.Unmarshal([]byte(out.Result), &in) != nil || in.Idle == nil {
		return true
	}
	return time.Duration(*in.Idle*float64(time.Second)) < userAway
}

// tellNews speaks finished jobs, errors, and timers from the ACP event stream
// once the user is at the computer.
func (j *voiceHub) tellNews(ctx context.Context, cp home.Fleet, d newsDesk) {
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
					j.agent.tell(view.MethodSpoke, map[string]string{"text": line})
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

func eventLine(ev home.FleetEvent) string {
	s := strings.TrimSpace(ev.Summary)
	if s == "" {
		return ""
	}
	switch ev.Kind {
	case home.EventTimerDone:
		return s
	case home.EventTurnDone:
		if ev.Detail != "" {
			return ev.Detail + ": " + s
		}
		return s
	case home.EventAgentError:
		return "It stopped: " + s
	default:
		return ""
	}
}

// watchWorking reports how many agents work, whenever that changes.
func watchWorking(ctx context.Context, cp home.Fleet, show func(int)) {
	last := 0
	count := func() {
		agents, err := cp.List(ctx)
		n := 0
		for _, a := range agents {
			if a.Status == home.StatusWorking {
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
				case home.EventAgentStarted, home.EventTurnStarted, home.EventTurnDone, home.EventAgentError, home.EventAgentStopped:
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
