package env

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client reaches the daemons of the owner's machines by their names.
type Client struct {
	Net *Tailnet

	Port int // where daemons listen; 0 is the usual port
}

func (c *Client) base(addr string) string {
	port := c.Port
	if port == 0 {
		port = Port
	}
	return "http://" + net.JoinHostPort(addr, strconv.Itoa(port))
}

// Found is a machine whose daemon answers.
type Found struct {
	Status
	base string
}

// Machines lists the machines whose daemon answers: this one first.
func (c *Client) Machines(ctx context.Context) ([]Found, error) {
	bases := []string{c.base("127.0.0.1")}
	others, err := c.Net.Machines(ctx)
	for _, m := range others {
		if m.Online {
			bases = append(bases, c.base(m.Addr))
		}
	}
	got := make([]*Found, len(bases))
	done := make(chan struct{}, len(bases))
	for i, b := range bases {
		go func() {
			defer func() { done <- struct{}{} }()
			ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			f := Found{base: b}
			if c.call(ctx, "GET", b+"/status", nil, &f.Status) == nil && f.Name != "" {
				got[i] = &f
			}
		}()
	}
	for range bases {
		<-done
	}
	var out []Found
	for _, f := range got {
		if f != nil {
			out = append(out, *f)
		}
	}
	return out, err
}

func (c *Client) at(ctx context.Context, machine string) (Found, error) {
	all, err := c.Machines(ctx)
	var names []string
	for _, f := range all {
		if strings.EqualFold(f.Name, machine) {
			return f, nil
		}
		names = append(names, f.Name)
	}
	if err != nil {
		return Found{}, fmt.Errorf("no machine %q: %w", machine, err)
	}
	return Found{}, fmt.Errorf("no machine %q answers (these do: %s)", machine, strings.Join(names, ", "))
}

func (c *Client) program(ctx context.Context, machine, name, rest string) (string, error) {
	f, err := c.at(ctx, machine)
	return f.base + "/programs/" + url.PathEscape(name) + rest, err
}

// Run starts a program on a machine; it keeps running when the caller leaves.
func (c *Client) Run(ctx context.Context, machine, name string, p Program) error {
	u, err := c.program(ctx, machine, name, "")
	if err != nil {
		return err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return c.call(ctx, "POST", u, body, nil)
}

// Programs lists what runs on a machine and what ended lately.
func (c *Client) Programs(ctx context.Context, machine string) ([]Running, error) {
	f, err := c.at(ctx, machine)
	if err != nil {
		return nil, err
	}
	return c.ProgramsOf(ctx, f)
}

// ProgramsOf is Programs for a machine that was just found.
func (c *Client) ProgramsOf(ctx context.Context, f Found) ([]Running, error) {
	var out []Running
	return out, c.call(ctx, "GET", f.base+"/programs", nil, &out)
}

// Output reads what a program said after from. With nothing new it waits.
func (c *Client) Output(ctx context.Context, machine, name string, from int64, wait time.Duration) (Output, error) {
	var out Output
	u, err := c.program(ctx, machine, name, fmt.Sprintf("?from=%d&wait=%s", from, wait))
	if err != nil {
		return out, err
	}
	return out, c.call(ctx, "GET", u, nil, &out)
}

// Send types text into a program.
func (c *Client) Send(ctx context.Context, machine, name, text string) error {
	u, err := c.program(ctx, machine, name, "/input")
	if err != nil {
		return err
	}
	return c.call(ctx, "POST", u, []byte(text), nil)
}

// Stop ends a program and what it started.
func (c *Client) Stop(ctx context.Context, machine, name string) error {
	u, err := c.program(ctx, machine, name, "")
	if err != nil {
		return err
	}
	return c.call(ctx, "DELETE", u, nil, nil)
}

// Like direct, without its short limit: an answer may be waited for.
var patient = &http.Client{Transport: direct.Transport, CheckRedirect: direct.CheckRedirect}

func (c *Client) call(ctx context.Context, method, url string, body []byte, into any) error {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	res, err := patient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		why, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return errors.New(strings.TrimSpace(string(why)))
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(into)
}
