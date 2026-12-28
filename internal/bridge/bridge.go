// Package bridge carries one talk between an editor and Axon: lines of JSON
// in, lines of JSON out. It knows the order of things (one turn at a time, a
// stop at any moment, an answer to everything asked) and nothing of what the
// requests mean: that is the Host's.
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"github.com/atakang7/axon/v2/internal/netx"
)

// ErrBusy answers what is asked during a turn, other than a stop.
var ErrBusy = errors.New("Stop the active turn before changing the session")

// Host is what stands behind the bridge. Its State, Do and After are called
// one at a time and never while Step runs.
type Host struct {
	State func() any                        // sent with every answer between turns
	Do    func(Request) (any, error)        // everything but a turn and a stop
	Step  func(context.Context, Turn) error // one turn; context.Canceled when it was stopped
	After func()                            // a turn has ended and the editor knows
	// Spoken brings what the user said to this window. It waits for a turn
	// that runs.
	Spoken <-chan Spoken
}

// Spoken is a turn asked by voice; Begun is called when it starts.
type Spoken struct {
	Text  string `json:"text"`
	Begun func() `json:"-"`
}

// Request is one line from the editor.
type Request struct {
	ID     string   `json:"id"`
	Type   string   `json:"type"`
	Text   string   `json:"text"`
	Images []string `json:"images"`
	Files  []string `json:"files"`
	raw    []byte
}

// Into reads the whole request, with the fields only the host knows.
func (r Request) Into(v any) error { return json.Unmarshal(r.raw, v) }

// Conn is the line to one editor.
type Conn struct {
	in     io.Reader
	mu     sync.Mutex
	out    io.Writer
	broken chan struct{} // the editor hears nothing any more
	busy   atomic.Bool
}

func New(in io.Reader, out io.Writer) *Conn {
	return &Conn{in: in, out: out, broken: make(chan struct{})}
}

// Busy says whether a turn runs.
func (c *Conn) Busy() bool { return c.busy.Load() }

// Send writes one message, whole, whoever else is writing.
func (c *Conn) Send(v any) {
	line, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintln(os.Stderr, "axon: not sent to the editor:", err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.broken:
		return
	default:
	}
	if _, err := c.out.Write(append(line, '\n')); err != nil {
		close(c.broken)
	}
}

func (c *Conn) Notice(text string) { c.Send(map[string]any{"type": "notice", "text": text}) }

// Serve answers the editor until it is gone, then stops the turn that runs
// and comes back when that has ended.
func (c *Conn) Serve(h Host) error {
	lines := netx.Lines(c.in)
	asked, left := make(chan []byte), make(chan struct{})
	defer close(left)
	go func() {
		defer close(asked)
		for lines.Scan() {
			select {
			case asked <- append([]byte(nil), lines.Bytes()...):
			case <-left:
				return
			}
		}
	}()

	var stop context.CancelFunc
	ended := make(chan error, 1)
	begin := func(t Turn) {
		var ctx context.Context
		ctx, stop = context.WithCancel(context.Background())
		go func() { ended <- guard(func() error { return h.Step(ctx, t) }) }()
	}
	finish := func(err error) {
		stop()
		stop = nil
		c.busy.Store(false)
		done := map[string]any{"type": "turn_complete", "ok": err == nil, "interrupted": errors.Is(err, context.Canceled)}
		if err != nil && !errors.Is(err, context.Canceled) {
			done["error"] = err.Error()
		}
		c.withState(h, done)
		c.Send(done)
		if h.After != nil {
			_ = guard(func() error { h.After(); return nil })
		}
	}
	defer func() {
		if stop != nil {
			stop()
			finish(<-ended)
		}
	}()

	for {
		spoken := h.Spoken
		if stop != nil {
			spoken = nil
		}
		select {
		case <-c.broken:
			return nil
		case err := <-ended:
			finish(err)
		case s := <-spoken:
			if s.Begun != nil {
				s.Begun()
			}
			c.Notice("Axon Voice: " + s.Text)
			c.start(h, Request{Type: "step", Text: s.Text}, begin)
		case line, ok := <-asked:
			if !ok {
				return lines.Err()
			}
			r := Request{raw: line}
			err := json.Unmarshal(line, &r)
			switch {
			case err != nil && r.ID == "":
				c.Notice("Invalid JSON request")
			case err != nil:
				c.answer(h, r, nil, err)
			case r.Type == "cancel":
				if stop != nil {
					stop()
				}
				c.answer(h, r, nil, nil)
			case stop != nil:
				c.answer(h, r, nil, ErrBusy)
			case r.Type == "step":
				c.start(h, r, begin)
			default:
				var reply any
				err := guard(func() (err error) { reply, err = h.Do(r); return err })
				c.answer(h, r, reply, err)
			}
		}
	}
}

// start says the turn is taken before anything of it is sent.
func (c *Conn) start(h Host, r Request, begin func(Turn)) {
	t, err := turnOf(r)
	c.busy.Store(err == nil)
	c.answer(h, r, nil, err)
	if err == nil {
		begin(t)
	}
}

func (c *Conn) answer(h Host, r Request, reply any, err error) {
	v := map[string]any{"type": "response", "id": r.ID, "ok": err == nil}
	if err != nil {
		v["error"] = err.Error()
	}
	if reply != nil {
		v["data"] = reply
	}
	if !c.Busy() {
		c.withState(h, v)
	}
	c.Send(v)
}

func (c *Conn) withState(h Host, v map[string]any) {
	_ = guard(func() error { v["state"] = h.State(); return nil })
}

// guard turns a crash into an error: one broken request must not cost the
// user the window's talk.
func guard(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "axon: %v\n%s", r, debug.Stack())
			err = fmt.Errorf("Axon broke on this: %v", r)
		}
	}()
	return f()
}
