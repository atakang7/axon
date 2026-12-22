package control

import (
	"context"
	"sync"
	"time"
)

// connection tells a worker that failed from a computer that lost its
// connection: then nobody else could do better, so the work waits.
type connection struct {
	up      func(ctx context.Context, runner string) bool
	had     sync.Map // runner -> it was up once: only what was there can be lost
	between time.Duration
}

// SetOnline tells how to see whether a runner's connection is up.
func (m *Manager) SetOnline(up func(ctx context.Context, runner string) bool) {
	m.mu.Lock()
	m.online = connection{up: up, between: 2 * time.Second}
	m.mu.Unlock()
}

func (c *connection) look(ctx context.Context, runner string) bool {
	up := c.up(ctx, runner)
	if up {
		c.had.Store(runner, true)
	}
	return up
}

// step has the worker do one piece of work. A lost connection and a limit that
// ends in a moment are waited out, and the same worker goes on: neither is
// worth a word to the user. waited is how long that took.
func (m *Manager) step(ctx context.Context, w *managedWorker, runner string, handle WorkerHandle, prompt string, onTool func(string)) (reply string, waited time.Duration, err error) {
	c := &m.online
	if _, had := c.had.Load(runner); c.up != nil && !had {
		go c.look(w.ctx, runner)
	}
	limits := 0
	for said := prompt; ; {
		reply, err = handle.Step(ctx, said, onTool)
		if err == nil || ctx.Err() != nil {
			return reply, waited, err
		}
		lost := time.Now()
		_, had := c.had.Load(runner)
		what, why, pause, over := "The connection was lost", "the connection", c.between, func() bool { return c.look(ctx, runner) }
		if c.up == nil || !had || over() {
			ends := limitEnds(err.Error(), lost)
			if ends.IsZero() || ends.Sub(lost) > limitShort || limits == limitTimes {
				return reply, waited, err
			}
			limits++
			what, why, pause = "A limit was reached", "its limit to end", ends.Sub(lost)
			over = func() bool { return !time.Now().Round(0).Before(ends) }
		}
		w.mu.Lock()
		w.state.CurrentTool, w.state.CurrentStep = "", "waiting for "+why
		w.state.UpdatedAt = lost
		w.mu.Unlock()
		for ; !over(); pause = min(pause*3/2, 30*time.Second) {
			select {
			case <-ctx.Done():
				return reply, waited + time.Since(lost), ctx.Err()
			case <-time.After(pause):
			}
		}
		waited += time.Since(lost)
		w.mu.Lock()
		w.state.CurrentStep, w.state.UpdatedAt = "thinking", time.Now()
		w.mu.Unlock()
		said = "[" + what + " in the middle of this. See what is there already, then go on with it.]\n" + prompt
	}
}
