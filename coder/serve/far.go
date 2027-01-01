package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/coder/host"
)

// Each process with sessions answers on a socket of this machine, named after
// the process: the session's lock file says which process holds it, so nobody
// has to keep a list.

// doorOf is the socket of process pid, in a folder only this user can enter.
func doorOf(pid int) (string, error) {
	dir := filepath.Join(os.TempDir(), "axon-"+strconv.Itoa(max(os.Getuid(), 0)))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || os.Getuid() > 0 && fi.Mode().Perm()&0o077 != 0 {
		return "", &fs.PathError{Op: "open", Path: dir, Err: errors.New("other users may enter it")}
	}
	return filepath.Join(dir, strconv.Itoa(pid)+".sock"), nil
}

// Listen lets other windows on this machine in. Without a socket the sessions
// work all the same, each in one window.
func (s *Server) Listen() {
	door, err := doorOf(os.Getpid())
	if err != nil {
		return
	}
	_ = os.Remove(door)
	ln, err := net.Listen("unix", door)
	if err != nil {
		fmt.Fprintln(os.Stderr, "axon: other windows cannot join this one:", err)
		return
	}
	s.mu.Lock()
	s.sock = ln
	s.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = s.Serve(patient{c})
			}()
		}
	}()
}

// patient gives up on a window that has stopped reading, so that it cannot
// hold up the agent.
type patient struct{ net.Conn }

func (p patient) Write(b []byte) (int, error) {
	_ = p.SetWriteDeadline(time.Now().Add(10 * time.Second))
	n, err := p.Conn.Write(b)
	if err != nil {
		_ = p.Conn.Close()
	}
	return n, err
}

// Join connects to the process that holds the session kept at path.
func Join(ctx context.Context, path string, w acp.Window) (*acp.Agent, error) {
	pid := host.LiveOwner(path)
	if pid == 0 {
		return nil, errors.New("nobody holds this session")
	}
	door, err := doorOf(pid)
	if err != nil {
		return nil, err
	}
	c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", door)
	if err != nil {
		return nil, err
	}
	return acp.Dial(ctx, c, w)
}

// openFar opens a session another process holds, and passes on what it says.
func (k *link) openFar(ctx context.Context, method string, o acp.Open, path string) (any, error) {
	w := acp.Window{
		Info:   acp.Info{Name: "axon", Version: host.Version},
		Update: func(id string, u acp.Update) { _ = k.Notify(acp.MethodUpdate, news{id, u}) },
		Extra:  func(m string, p json.RawMessage) { _ = k.Notify(m, p) },
		Ask: func(ctx context.Context, q acp.Question) string {
			id, _ := k.Ask(ctx, q)
			return id
		},
	}
	if k.ours {
		w.Meta = json.RawMessage(`{"axon":{}}`)
	}
	peer, err := Join(ctx, path, w)
	if err != nil {
		return nil, err
	}
	var back json.RawMessage
	if err := peer.Call(ctx, method, o, &back); err != nil {
		peer.Hangup()
		return nil, err
	}
	if o.SessionID == "" {
		var opened acp.Opened
		_ = json.Unmarshal(back, &opened)
		o.SessionID = opened.SessionID
	}
	k.mu.Lock()
	if k.far != nil {
		k.far[o.SessionID] = peer
	}
	k.mu.Unlock()
	return back, nil
}

func (k *link) peer(id string) *acp.Agent {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.far[id]
}

func (k *link) drop(id string) {
	k.mu.Lock()
	peer := k.far[id]
	delete(k.far, id)
	k.mu.Unlock()
	if peer != nil {
		peer.Hangup()
	}
}

// relay passes a message on to the process that holds the session. Once that
// process has gone, the session is opened here and goes on.
func (k *link) relay(ctx context.Context, peer *acp.Agent, id, method string, params json.RawMessage) (any, error) {
	switch method {
	case acp.MethodCancel:
		return nil, peer.Notify(method, params)
	case acp.MethodClose:
		return acp.Later(func() (any, error) { k.drop(id); return struct{}{}, nil }), nil
	}
	return acp.Later(func() (any, error) {
		select {
		case <-peer.Gone():
		default:
			var back json.RawMessage
			err := peer.Call(ctx, method, params, &back)
			var ended *acp.Error
			if !errors.As(err, &ended) || ended.Code != codeEnded {
				return back, err // a prompt whose process died may have done its work: never do it twice
			}
		}
		k.drop(id)
		if _, err := k.open(ctx, acp.MethodResume, acp.Open{SessionID: id}); err != nil {
			return nil, err
		}
		again, err := k.handle(ctx, method, params)
		if later, ok := again.(acp.Later); ok {
			return later()
		}
		return again, err
	}), nil
}
