package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/together"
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
		f.Front = frontOf(j.deskTools.Desktop)
	}()
}

func frontOf(d desk.DesktopController) (f voice.Front) {
	if f.Title = desk.InFront(d); f.Title != "" {
		f.Project, _ = control.ProjectIn(f.Title, localProjects())
	}
	return f
}

// hand is what the user last had in front of them at one machine, and how long
// ago they touched it.
type hand struct {
	voice.Front
	Idle time.Duration `json:"idle"`
}

// longAgo stands for a desktop that cannot tell when it was last touched: any
// machine that can comes first.
const longAgo = 365 * 24 * time.Hour

// handAt is false where nobody works, such as a server.
func handAt(d desk.DesktopController) (hand, bool) {
	idle, err := d.IdleFor()
	f := frontOf(d)
	if err != nil {
		return hand{f, longAgo}, f.Title != ""
	}
	return hand{f, idle}, true
}

// serveHand tells the user's other machines, when one asks: nothing is watched
// or kept in between.
func serveHand(d desk.DesktopController, allow func(*http.Request) bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !allow(r) {
			http.Error(w, "only the user's own machines may ask", http.StatusForbidden)
			return
		}
		h, ok := handAt(d)
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(h)
	}
}

const handWait = 1500 * time.Millisecond

// lastHand is the window the user left at whichever of their machines they
// touched last. One in private there is nothing, not the next machine's.
func lastHand(ctx context.Context, d desk.DesktopController, g *together.Group) voice.Front {
	ctx, cancel := context.WithTimeout(ctx, handWait)
	defer cancel()
	var mu sync.Mutex
	var best hand
	found := false
	take := func(h hand) {
		mu.Lock()
		defer mu.Unlock()
		if !found || h.Idle < best.Idle {
			best, found = h, true
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if h, ok := handAt(d); ok {
			take(h)
		}
	})
	if g != nil {
		for _, m := range g.Others(ctx) {
			wg.Go(func() {
				var h hand
				if m.Get(ctx, "/v1/hand", &h) == nil {
					h.Machine = m.Name
					take(h)
				}
			})
		}
	}
	wg.Wait()
	return best.Front
}

// see makes f what is in front of the user.
func (j *voiceHub) see(f voice.Front) {
	w := &frontWindow{Front: f, known: make(chan struct{})}
	close(w.known)
	j.front.Store(w)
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
