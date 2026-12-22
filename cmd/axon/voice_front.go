package main

import (
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/voice"
)

// frontWait is how long an answer waits to learn what is in front of the user.
const frontWait = 300 * time.Millisecond

type frontWindow struct {
	voice.Front
	known chan struct{}
}

// glance notes the window in front of the user as they begin to speak: "make
// this blue" means what they see now, not what is there when they finish.
func (j *voiceHub) glance() {
	f := &frontWindow{known: make(chan struct{})}
	j.front.Store(f)
	go func() {
		defer close(f.known)
		j.ensureBrain(nil)
		if f.Title = desk.InFront(j.deskTools.Desktop); f.Title != "" {
			f.Project, _ = control.ProjectIn(f.Title, localProjects())
		}
	}()
}

func (j *voiceHub) inFront() voice.Front {
	f := j.front.Load()
	if f == nil {
		return voice.Front{}
	}
	select {
	case <-f.known:
		return f.Front
	case <-time.After(frontWait):
		return voice.Front{}
	}
}
