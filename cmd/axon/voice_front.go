package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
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

// hand is where the user last was: what they had in front of them at one
// machine, and how long ago they touched it.
type hand struct {
	voice.Front
	Idle time.Duration `json:"idle"`
	// Hears is whether a result told at that machine reaches them there.
	Hears bool `json:"hears,omitempty"`
}

// longAgo stands for a desktop that cannot tell when it was last touched: any
// machine that can comes first.
const longAgo = 365 * 24 * time.Hour

// there is whether the user is at that machine to be told something. One that
// cannot tell counts, or it would never say anything.
func (h hand) there() bool { return h.Hears && (h.Idle < userAway || h.Idle == longAgo) }

const handWait = 1500 * time.Millisecond

// hands finds the user among their machines. It asks only when somebody wants
// to know: nothing is watched or kept in between.
type hands struct {
	desk  desk.DesktopController
	group *together.Group // nil: this machine only
	hears func() bool     // whether a voice listens here
}

// near is when this machine was last touched, without a look at its windows.
func (s hands) near() hand {
	h := hand{Hears: s.hears != nil && s.hears()}
	var err error
	if h.Idle, err = s.desk.IdleFor(); err != nil {
		h.Idle = longAgo
	}
	return h
}

// here is false where nobody works, such as a server.
func (s hands) here() (hand, bool) {
	h := s.near()
	h.Front = frontOf(s.desk)
	return h, h.Idle != longAgo || h.Title != "" || h.Hears
}

func (s hands) others(ctx context.Context) []hand {
	if s.group == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, handWait)
	defer cancel()
	var mu sync.Mutex
	var all []hand
	var wg sync.WaitGroup
	for _, m := range s.group.Others(ctx) {
		wg.Go(func() {
			var h hand
			if m.Get(ctx, "/v1/hand", &h) == nil {
				h.Machine = m.Name
				mu.Lock()
				defer mu.Unlock()
				all = append(all, h)
			}
		})
	}
	wg.Wait()
	return all
}

// last is the window the user left at whichever machine they touched last. One
// in private there is nothing, not the next machine's.
func (s hands) last(ctx context.Context) voice.Front {
	best, found := s.here()
	for _, h := range s.others(ctx) {
		if !found || h.Idle < best.Idle {
			best, found = h, true
		}
	}
	return best.Front
}

// toldHere is whether this is the machine to tell the user something: they are
// at it, and were at no other one since.
func (s hands) toldHere(ctx context.Context) bool {
	me := s.near()
	if !me.there() {
		return false
	}
	for _, h := range s.others(ctx) {
		if h.there() && h.Idle < me.Idle {
			return false
		}
	}
	return true
}

// away is whether the user is at none of their machines.
func (s hands) away() bool {
	if s.near().there() {
		return false
	}
	for _, h := range s.others(context.Background()) {
		if h.there() {
			return false
		}
	}
	return true
}

// ServeHTTP is GET /v1/hand, for the user's other machines, and
// GET /v1/hand/here, for this one's voice: may it speak? 204 or 409.
func (s hands) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/here") {
		if !s.toldHere(r.Context()) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.group == nil || !s.group.Allow(r) {
		http.Error(w, "only the user's own machines may ask", http.StatusForbidden)
		return
	}
	h, ok := s.here()
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(h)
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
