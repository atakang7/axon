package feedback

import (
	"context"
	"errors"
	"sync"
	"time"
)

// comeBack is how long an answer waits for the page that asked. After that it
// goes to the user wherever they are.
const comeBack = 20 * time.Second

// keepAsked is how long the same wish, sent again, counts once.
const keepAsked = 24 * time.Hour

var errAskedBefore = errors.New("I have that already, and I was started again meanwhile. The answer comes by itself")

// asking is one wish from a page that may lose its line before the answer.
type asking struct {
	done   chan struct{} // closed once answer and err are set
	answer string
	err    error
	over   sync.Once // the user has the answer, or it is on another way to them
}

// ask answers what a page sent under its own key. The page sends it again until
// it has the answer, and then says so with got.
func (r *Router) ask(ctx context.Context, key, text string) (string, error) {
	r.mu.Lock()
	a := r.asks[key]
	if a == nil {
		if r.heard("ask/" + key) {
			r.mu.Unlock()
			return "", errAskedBefore
		}
		_ = r.known.SayUntil("ask/"+key, true, time.Now().Add(keepAsked))
		a = &asking{done: make(chan struct{})}
		if r.asks == nil {
			r.asks = map[string]*asking{}
		}
		r.asks[key] = a
		go func() {
			// A phone that locks or loses its line has still said it.
			a.answer, a.err = r.Ask(context.WithoutCancel(ctx), text)
			close(a.done)
			time.AfterFunc(r.comeBack, func() { r.settle(a, false) })
			time.AfterFunc(keepAsked, func() {
				r.mu.Lock()
				defer r.mu.Unlock()
				delete(r.asks, key)
			})
		}()
	}
	r.mu.Unlock()
	select {
	case <-a.done:
		return a.answer, a.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// got is the page saying that the user sees the answer.
func (r *Router) got(key string) {
	r.mu.Lock()
	a := r.asks[key]
	r.mu.Unlock()
	if a == nil {
		return
	}
	select {
	case <-a.done:
		r.settle(a, true)
	default:
	}
}

func (r *Router) settle(a *asking, seen bool) {
	a.over.Do(func() {
		switch {
		case a.err == nil && a.answer == "": // nothing to tell
		case a.err != nil && !seen:
			r.Remind(a.err.Error(), time.Now(), nil, nil)
		case a.err == nil && r.Got != nil:
			r.Got(a.answer, seen)
		case a.err == nil && !seen:
			r.Remind(a.answer, time.Now(), nil, nil)
		}
	})
}
