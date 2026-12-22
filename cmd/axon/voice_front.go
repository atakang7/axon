package main

import (
	"time"

	"github.com/atakang7/axon/v2/internal/desk"
)

// frontWait is how long an answer waits to learn what is in front of the user.
const frontWait = 300 * time.Millisecond

type frontWindow struct {
	title string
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
		f.title = desk.InFront(j.deskTools.Desktop)
	}()
}

func (j *voiceHub) inFront() string {
	f := j.front.Load()
	if f == nil {
		return ""
	}
	select {
	case <-f.known:
		return f.title
	case <-time.After(frontWait):
		return ""
	}
}
