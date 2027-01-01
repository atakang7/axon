// Package acp is the language windows and agents speak: the Agent Client
// Protocol, version 1. It knows the messages and how they travel, and nothing
// about Axon's own agent, so any part can hold either end.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// Error is an answer that says no.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// The codes JSON-RPC gives meaning to.
const (
	CodeParse         = -32700
	CodeNoMethod      = -32601
	CodeInvalidParams = -32602
	CodeInternal      = -32603
)

// ErrClosed is what a call gets when the other side went away before answering.
var ErrClosed = errors.New("acp: the other side is gone")

// NoMethod is the answer to a request nobody here understands.
func NoMethod(method string) *Error {
	return &Error{Code: CodeNoMethod, Message: "method not found: " + method}
}

// Invalid is the answer to a request that makes no sense.
func Invalid(err error) *Error { return &Error{Code: CodeInvalidParams, Message: err.Error()} }

// Later is the rest of an answer that takes time. Messages are handled one
// after another, in the order they came; what a handler returns as Later runs
// beside the messages that follow, and may itself call the other side.
type Later func() (any, error)

// Handler answers one message. A notification's answer goes nowhere.
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Conn is one two-way connection: either side may ask, tell and answer.
type Conn struct {
	w  io.Writer
	wm sync.Mutex

	mu      sync.Mutex
	next    int
	waiting map[string]chan message
	closed  bool

	r      io.Reader
	handle Handler
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// NewConn talks over r and w, one JSON message on each line. Nothing is read
// until Serve runs.
func NewConn(r io.Reader, w io.Writer, h Handler) *Conn {
	return &Conn{r: r, w: w, handle: h, waiting: map[string]chan message{}}
}

// Serve reads until the other side closes its end, then waits for the answers
// still being worked on.
func (c *Conn) Serve(ctx context.Context) error {
	var later sync.WaitGroup
	defer later.Wait()
	defer c.hangUp()
	in := bufio.NewReaderSize(c.r, 64<<10)
	for {
		line, err := in.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			c.receive(ctx, line, &later)
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
				return nil
			}
			return fmt.Errorf("acp: %w", err)
		}
	}
}

func (c *Conn) receive(ctx context.Context, line []byte, later *sync.WaitGroup) {
	var m message
	if json.Unmarshal(line, &m) != nil {
		_ = c.write(message{ID: json.RawMessage("null"), Error: &Error{Code: CodeParse, Message: "parse error"}})
		return
	}
	if m.Method == "" {
		c.mu.Lock()
		ch := c.waiting[string(m.ID)]
		delete(c.waiting, string(m.ID))
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
		return
	}
	result, err := c.handle(ctx, m.Method, m.Params)
	rest, ok := result.(Later)
	if !ok || err != nil {
		c.answer(m.ID, result, err)
		return
	}
	later.Add(1)
	go func() {
		defer later.Done()
		result, err := rest()
		c.answer(m.ID, result, err)
	}()
}

func (c *Conn) answer(id json.RawMessage, result any, err error) {
	if len(id) == 0 {
		return
	}
	m := message{ID: id}
	if err == nil {
		if result == nil {
			result = struct{}{}
		}
		m.Result, err = json.Marshal(result)
	}
	if err != nil {
		m.Result = nil
		if !errors.As(err, &m.Error) {
			m.Error = &Error{Code: CodeInternal, Message: err.Error()}
		}
	}
	_ = c.write(m)
}

// Call asks the other side and waits for its answer, which it decodes into
// result unless that is nil.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan message, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.next++
	id := strconv.Itoa(c.next)
	c.waiting[id] = ch
	c.mu.Unlock()
	if err := c.write(message{ID: json.RawMessage(id), Method: method, Params: raw}); err != nil {
		c.forget(id)
		return err
	}
	select {
	case <-ctx.Done():
		c.forget(id)
		return ctx.Err()
	case m, ok := <-ch:
		switch {
		case !ok:
			return ErrClosed
		case m.Error != nil:
			return m.Error
		case result == nil:
			return nil
		}
		return json.Unmarshal(m.Result, result)
	}
}

// Notify tells the other side something that needs no answer.
func (c *Conn) Notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(message{Method: method, Params: raw})
}

func (c *Conn) forget(id string) {
	c.mu.Lock()
	delete(c.waiting, id)
	c.mu.Unlock()
}

// hangUp tells every call still waiting that no answer will come.
func (c *Conn) hangUp() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for id, ch := range c.waiting {
		delete(c.waiting, id)
		close(ch)
	}
}

func (c *Conn) write(m message) error {
	m.JSONRPC = "2.0"
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wm.Lock()
	defer c.wm.Unlock()
	_, err = c.w.Write(append(line, '\n'))
	return err
}
