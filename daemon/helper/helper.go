// Package helper is the daemon's way to pc-helper, a program of its own that
// speaks MCP on its input and output.
package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/daemon/internal/proctree"
)

// Client starts pc-helper when first asked, keeps it, and starts it again
// after it died. Calls may run at the same time.
type Client struct {
	command func() (*exec.Cmd, error)

	mu     sync.Mutex // guards now and closed
	now    *child
	closed bool
}

// New is the way to the pc-helper of this axon.
func New() *Client {
	return &Client{command: func() (*exec.Cmd, error) {
		exe, args, err := piece.Program(piece.PCHelper)
		if err != nil {
			return nil, err
		}
		cmd := exec.Command(exe, args...)
		// No console window; and no job object, so what it opens stays open.
		proctree.DetachNoBreakaway(cmd)
		return cmd, nil
	}}
}

// planLimit is how long a plan may take before the person is asked without it.
const planLimit = 10 * time.Second

// Plan says a job in plain words. When pc-helper can't say, it does not
// "only look", so a person is still asked.
func (c *Client) Plan(tool, args string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), planLimit)
	defer cancel()
	var out struct {
		What  string `json:"what"`
		Looks bool   `json:"looks"`
	}
	if err := c.call(ctx, "_axon/plan", tool, args, &out); err != nil || out.What == "" {
		return tool, false
	}
	return out.What, out.Looks
}

// Do runs one job and returns its result and receipt.
func (c *Client) Do(ctx context.Context, tool, args string) (string, string) {
	var out struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Meta struct {
			Axon struct {
				Receipt string `json:"receipt"`
			} `json:"axon"`
		} `json:"_meta"`
	}
	if err := c.call(ctx, "tools/call", tool, args, &out); err != nil {
		return err.Error(), "pc-helper failed: " + err.Error()
	}
	if len(out.Content) == 0 {
		return "pc-helper gave no result", "pc-helper failed"
	}
	return out.Content[0].Text, out.Meta.Axon.Receipt
}

// Close ends pc-helper. It is not started again.
func (c *Client) Close() {
	c.mu.Lock()
	p := c.now
	c.now, c.closed = nil, true
	c.mu.Unlock()
	if p == nil {
		return
	}
	_ = p.in.Close() // it ends when its input does
	select {
	case <-p.gone:
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.gone
	}
}

var errDied = errors.New("pc-helper stopped while doing this job; it may or may not have happened")

func (c *Client) call(ctx context.Context, method, tool, args string, out any) error {
	// Arguments that are not JSON go as a string, for pc-helper to refuse.
	var arguments any = args
	if json.Valid([]byte(args)) {
		arguments = json.RawMessage(args)
	}
	p, id, answer, err := c.ask()
	if err != nil {
		return fmt.Errorf("pc-helper could not be started: %w", err)
	}
	defer p.forget(id)
	if err := p.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method,
		"params": map[string]any{"name": tool, "arguments": arguments}}); err != nil {
		return errDied
	}
	select {
	case r, ok := <-answer:
		if !ok {
			return errDied
		}
		if r.Error != nil {
			return errors.New("pc-helper: " + r.Error.Message)
		}
		return json.Unmarshal(r.Result, out)
	case <-ctx.Done():
		_ = p.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id}})
		return ctx.Err()
	}
}

// ask books a place for one answer, on a pc-helper that is alive.
func (c *Client) ask() (*child, int, chan reply, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, 0, nil, errors.New("the daemon is ending")
	}
	if c.now != nil {
		if id, answer, ok := c.now.expect(); ok {
			return c.now, id, answer, nil
		}
	}
	p, err := start(c.command)
	if err != nil {
		return nil, 0, nil, err
	}
	c.now = p
	id, answer, ok := p.expect()
	if !ok {
		return nil, 0, nil, errDied
	}
	return p, id, answer, nil
}

type reply struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// child is one run of pc-helper.
type child struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	gone chan struct{} // closed when it has ended

	write sync.Mutex // guards in

	mu      sync.Mutex // guards the rest
	dead    bool
	last    int
	waiting map[int]chan reply
}

func start(command func() (*exec.Cmd, error)) (*child, error) {
	cmd, err := command()
	if err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &child{cmd: cmd, in: in, gone: make(chan struct{}), waiting: map[int]chan reply{}}
	go p.read(out)
	// Its answer to this is nobody's; a server wants it first.
	_ = p.send(map[string]any{"jsonrpc": "2.0", "id": "init", "method": "initialize", "params": map[string]any{
		"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "axon-daemon", "version": "1"},
	}})
	_ = p.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return p, nil
}

func (p *child) read(out io.Reader) {
	dec := json.NewDecoder(out)
	for {
		var r reply
		if dec.Decode(&r) != nil {
			break
		}
		id, err := strconv.Atoi(string(r.ID))
		if err != nil {
			continue
		}
		p.mu.Lock()
		if answer := p.waiting[id]; answer != nil {
			delete(p.waiting, id)
			answer <- r
		}
		p.mu.Unlock()
	}
	p.mu.Lock()
	p.dead = true
	for _, answer := range p.waiting {
		close(answer)
	}
	p.waiting = nil
	p.mu.Unlock()
	_ = p.cmd.Process.Kill() // in case it only stopped making sense
	_ = p.cmd.Wait()
	close(p.gone)
}

func (p *child) expect() (int, chan reply, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dead {
		return 0, nil, false
	}
	p.last++
	answer := make(chan reply, 1)
	p.waiting[p.last] = answer
	return p.last, answer, true
}

func (p *child) forget(id int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.waiting, id)
}

func (p *child) send(m any) error {
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	p.write.Lock()
	defer p.write.Unlock()
	_, err = p.in.Write(append(line, '\n'))
	return err
}
