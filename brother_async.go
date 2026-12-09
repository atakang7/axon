package axon

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// Brother's first answer of a run (the bar: criteria, traps, done-check)
// takes minutes. The run does not wait for it: the call returns at once, the
// model reads code and writes the failing test meanwhile, and the answer is
// added to the first tool result after it arrives. A run cannot finish before
// the answer is in and checked against.

const brotherPendingMsg = "brother is setting the bar (1-4 min). Its answer will arrive as a [brother answered] note, after a later tool result or right before you finish. Meanwhile do what any answer needs: read the code, write a failing test for the request, make the obvious fix. Do not finish before the answer arrives."

type pendingBrother struct {
	mu        sync.Mutex
	done      chan struct{}
	out       string
	failed    bool
	delivered bool
}

// startBrother runs a brother call in the background and returns the
// placeholder result.
func (a *Agent) startBrother(ctx context.Context, t Tool, tc ToolCall, input json.RawMessage) string {
	p := &pendingBrother{done: make(chan struct{})}
	a.brotherMu.Lock()
	a.brother = p
	a.brotherMu.Unlock()
	go func() {
		began := time.Now()
		out, err := t.Fn(withToolCall(context.WithoutCancel(ctx), tc.ID), input)
		a.watch.observe(tc.Function.Name, input, out, err != nil, time.Since(began))
		if err != nil {
			out = err.Error()
		}
		p.mu.Lock()
		p.out, p.failed = out, err != nil
		p.mu.Unlock()
		close(p.done)
	}()
	return brotherPendingMsg
}

// asyncBrother: only the run's first brother call, the spec, runs in the
// background; later ones are sign-offs whose verdict the model needs now.
func (a *Agent) asyncBrother(name, id string) bool {
	if !isBrotherTool(name) || strings.HasPrefix(id, "memory-") || strings.HasPrefix(id, "ideal-") {
		return false
	}
	a.brotherMu.Lock()
	started := a.brother != nil
	a.brotherMu.Unlock()
	return !started && a.judgeCount(isBrotherTool) == 0
}

// brotherAnswer returns the answer once, as soon as it is in; wait blocks
// until it is (or ctx ends). Empty when there is nothing new.
func (a *Agent) brotherAnswer(ctx context.Context, wait bool) string {
	a.brotherMu.Lock()
	p := a.brother
	a.brotherMu.Unlock()
	if p == nil {
		return ""
	}
	if wait {
		select {
		case <-p.done:
		case <-ctx.Done():
			return ""
		}
	} else {
		select {
		case <-p.done:
		default:
			return ""
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.delivered {
		return ""
	}
	p.delivered = true
	if p.failed || a.watch.brotherDown() {
		return "\n\n[brother failed and is down for this run: write the acceptance criteria yourself from the request and memory, test each one, and finish.]"
	}
	return "\n\n[brother answered: HERE is the answer to your first brother call (it arrived after your last tool call). These are the acceptance criteria; put each into todo_write, give each a test, and fix what your work so far misses:]\n" + p.out
}

func (a *Agent) resetBrother() {
	a.brotherMu.Lock()
	a.brother = nil
	a.brotherMu.Unlock()
}

// brotherStarted: the spec call is out. Work proceeds beside it; the run is
// checked against its answer before it may finish (see loop.go).
func (a *Agent) brotherStarted() bool {
	a.brotherMu.Lock()
	defer a.brotherMu.Unlock()
	return a.brother != nil
}
