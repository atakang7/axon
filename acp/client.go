package acp

import (
	"context"
	"encoding/json"
	"io"
)

// Window is what a window does with what an agent tells and asks it. Every
// field may be left out.
type Window struct {
	Info Info
	// Meta goes along with the first message, under clientCapabilities.
	Meta json.RawMessage

	Update func(sessionID string, u Update)
	// Ask returns the id of the answer chosen, "" for none.
	Ask func(ctx context.Context, q Question) string
	// Extra gets messages outside the protocol, their names starting with "_".
	Extra func(method string, params json.RawMessage)
}

// Agent is an agent on the other end of a connection.
type Agent struct {
	*Conn
	Info  Info
	Loads bool // it can reopen a session
	Lists bool // it can list its sessions

	rw   io.ReadWriteCloser
	done chan struct{}
}

// Dial says hello to the agent behind rw.
func Dial(ctx context.Context, rw io.ReadWriteCloser, w Window) (*Agent, error) {
	a := &Agent{rw: rw, done: make(chan struct{})}
	a.Conn = NewConn(rw, rw, w.handle)
	go func() {
		defer close(a.done)
		_ = a.Serve(context.WithoutCancel(ctx))
	}()
	hello := map[string]any{
		"protocolVersion":    1,
		"clientInfo":         w.Info,
		"clientCapabilities": map[string]any{"_meta": w.Meta},
	}
	if w.Meta == nil {
		hello["clientCapabilities"] = struct{}{}
	}
	var back struct {
		AgentInfo         Info `json:"agentInfo"`
		AgentCapabilities struct {
			LoadSession         bool `json:"loadSession"`
			SessionCapabilities struct {
				List *struct{} `json:"list"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
	}
	if err := a.Call(ctx, MethodInitialize, hello, &back); err != nil {
		a.Hangup()
		return nil, err
	}
	a.Info, a.Loads = back.AgentInfo, back.AgentCapabilities.LoadSession
	a.Lists = back.AgentCapabilities.SessionCapabilities.List != nil
	return a, nil
}

func (w Window) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch {
	case method == MethodUpdate:
		var n struct {
			SessionID string `json:"sessionId"`
			Update    Update `json:"update"`
		}
		if w.Update != nil && json.Unmarshal(params, &n) == nil {
			w.Update(n.SessionID, n.Update)
		}
		return nil, nil
	case method == MethodAsk:
		var q Question
		if err := json.Unmarshal(params, &q); err != nil {
			return nil, Invalid(err)
		}
		return Later(func() (any, error) {
			if w.Ask != nil {
				if id := w.Ask(ctx, q); id != "" {
					return answered{outcome{Outcome: "selected", OptionID: id}}, nil
				}
			}
			return answered{outcome{Outcome: "cancelled"}}, nil
		}), nil
	case method != "" && method[0] == '_' && w.Extra != nil:
		w.Extra(method, params)
		return nil, nil
	}
	return nil, NoMethod(method)
}

// Ask asks the window on the other end "may I?" and returns the id of the
// answer chosen, "" for none.
func (c *Conn) Ask(ctx context.Context, q Question) (string, error) {
	var back answered
	err := c.Call(ctx, MethodAsk, q, &back)
	return back.Outcome.OptionID, err
}

// Open starts a session, or reopens the one o names; the agent then tells what
// was said in it before Open returns.
func (a *Agent) Open(ctx context.Context, o Open) (Opened, error) {
	method := MethodNew
	if o.SessionID != "" {
		method = MethodLoad
	}
	if o.MCPServers == nil {
		o.MCPServers = []MCPServer{}
	}
	var back Opened
	err := a.Call(ctx, method, o, &back)
	if back.SessionID == "" {
		back.SessionID = o.SessionID
	}
	return back, err
}

// Sessions lists the sessions the agent can reopen, every page of them. An
// empty cwd asks for those of every folder.
func (a *Agent) Sessions(ctx context.Context, cwd string) ([]Session, error) {
	var all []Session
	for cursor := ""; ; {
		ask := map[string]string{}
		if cwd != "" {
			ask["cwd"] = cwd
		}
		if cursor != "" {
			ask["cursor"] = cursor
		}
		var page struct {
			Sessions []Session `json:"sessions"`
			Next     string    `json:"nextCursor"`
		}
		if err := a.Call(ctx, MethodList, ask, &page); err != nil {
			return all, err
		}
		all = append(all, page.Sessions...)
		if page.Next == "" || page.Next == cursor {
			return all, nil
		}
		cursor = page.Next
	}
}

// Prompt asks a session to work and waits until it has. When ctx ends first
// the work is cancelled, and Prompt waits for the agent to say so.
func (a *Agent) Prompt(ctx context.Context, p Prompt) (Done, error) {
	stop := context.AfterFunc(ctx, func() { _ = a.Cancel(p.SessionID) })
	defer stop()
	var d Done
	err := a.Call(context.WithoutCancel(ctx), MethodPrompt, p, &d)
	return d, err
}

// Cancel stops what a session is doing.
func (a *Agent) Cancel(sessionID string) error {
	return a.Notify(MethodCancel, map[string]string{"sessionId": sessionID})
}

// Set chooses a value for one of a session's options.
func (a *Agent) Set(ctx context.Context, sessionID, option, value string) error {
	return a.Call(ctx, MethodSetOption, map[string]string{"sessionId": sessionID, "configId": option, "value": value}, nil)
}

// SetMode has a session work in one of its Modes.
func (a *Agent) SetMode(ctx context.Context, sessionID, mode string) error {
	return a.Call(ctx, MethodSetMode, map[string]string{"sessionId": sessionID, "modeId": mode}, nil)
}

// CloseSession stops a session's work and lets go of it.
func (a *Agent) CloseSession(ctx context.Context, sessionID string) error {
	return a.Call(ctx, MethodClose, map[string]string{"sessionId": sessionID}, nil)
}

// Hangup leaves the agent. Work it is doing goes on.
func (a *Agent) Hangup() {
	_ = a.rw.Close()
	<-a.done
}

// Gone is closed when the connection is over, from either side.
func (a *Agent) Gone() <-chan struct{} { return a.done }
