// Package serve lets windows drive Coder in ACP: over a process's own input
// and output, or over a socket on this machine when the session a window wants
// is already running in another process.
package serve

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/plug/files"
	axon "github.com/atakang7/axon/v2/runtime"
)

// Server holds the sessions running in this process and the windows that look
// at them.
type Server struct {
	host.Launch
	ctx context.Context
	// Limit bounds the model calls of one prompt, 0 for no limit.
	Limit int

	opening sync.Mutex // sessions open one at a time

	mu          sync.Mutex
	sessions    map[string]*session // by every id they have had
	current     *session
	stored      axon.SessionStore
	sock        io.Closer
	voiceCancel context.CancelFunc
	voiceDone   chan struct{}
}

// New is a server whose work ends with ctx. Close it.
func New(ctx context.Context, l host.Launch) *Server {
	return &Server{Launch: l, ctx: ctx, Limit: host.MaxIterationsOnce, sessions: map[string]*session{}}
}

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }

// Run serves the window on this process's input and output. When it leaves,
// work it asked for is finished first.
func Run(l host.Launch) error {
	outliveWindow()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	s := New(ctx, l)
	s.Listen()
	s.WatchVoice()
	ended := make(chan error, 1)
	go func() { ended <- s.Serve(stdio{}) }()
	var err error
	select {
	case err = <-ended:
	case <-ctx.Done():
	}
	s.Close()
	return err
}

// Serve talks to one window until it leaves and the work it asked for is done.
func (s *Server) Serve(rw io.ReadWriter) error {
	k := &link{srv: s, far: map[string]*acp.Agent{}}
	k.Conn = acp.NewConn(rw, rw, k.handle)
	err := k.Conn.Serve(s.ctx)
	k.leave()
	return err
}

// Close waits for running work and ends every session.
func (s *Server) Close() {
	s.mu.Lock()
	voiceCancel, voiceDone := s.voiceCancel, s.voiceDone
	s.voiceCancel, s.voiceDone = nil, nil
	s.mu.Unlock()
	if voiceCancel != nil {
		voiceCancel()
	}
	for _, one := range s.all() {
		one.close()
	}
	if voiceDone != nil {
		<-voiceDone
	}
	s.mu.Lock()
	sock := s.sock
	s.sock = nil
	s.mu.Unlock()
	if sock != nil {
		_ = sock.Close()
	}
}

// WatchVoice announces the active session to Axon Voice and answers requests
// dropped in this process's voice inbox until Close.
func (s *Server) WatchVoice() {
	s.mu.Lock()
	if s.voiceCancel != nil {
		s.mu.Unlock()
		return
	}
	vctx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	s.voiceCancel, s.voiceDone = cancel, done
	s.mu.Unlock()

	go func() {
		defer close(done)
		requests := make(chan host.VoiceRequest)
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			host.WatchVoice(vctx, s.voicePresence, requests)
		}()
		for {
			select {
			case <-vctx.Done():
				<-watchDone
				return
			case req := <-requests:
				one := s.activeSession()
				if one == nil {
					host.AnswerVoice(req.Reply, axon.StepResult{}, errors.New("no active session"))
					continue
				}
				res, err := one.askVoice(s.ctx, req.Text)
				host.AnswerVoice(req.Reply, res, err)
			}
		}
	}()
}

func (s *Server) voicePresence() host.VoicePresence {
	if one := s.activeSession(); one != nil {
		return host.PresenceOf(one.agent, one.working)()
	}
	cwd := s.Launch.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	return host.VoicePresence{PID: os.Getpid(), Cwd: cwd}
}

func (s *Server) activeSession() *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil {
		return s.current
	}
	for _, one := range s.sessions {
		return one
	}
	return nil
}

func (s *Server) all() []*session {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := map[*session]bool{}
	for _, one := range s.sessions {
		seen[one] = true
	}
	return slices.Collect(maps.Keys(seen))
}

func (s *Server) get(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

// Agent returns the underlying runtime agent for an in-process client.
func (s *Server) Agent(id string) *axon.Agent {
	if one := s.get(id); one != nil {
		return one.agent
	}
	return nil
}

func (s *Server) know(id string, one *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[id] = one
	s.current = one
}

func (s *Server) forget(one *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.sessions, func(_ string, o *session) bool { return o == one })
	if s.current == one {
		s.current = nil
	}
}

// saved lists the sessions that can be reopened, newest first.
func (s *Server) saved() ([]axon.SessionMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stored == nil {
		store, err := s.Launch.Sessions()
		if err != nil || store == nil {
			return nil, err
		}
		s.stored = store
	}
	list, err := s.stored.List()
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(list, func(a, b axon.SessionMeta) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return list, nil
}

// ours is what a window of ours adds to a message, under "axon".
type ours struct {
	Axon struct {
		// Path is the session's file, for a window that keeps its own; "" is
		// the one session every folder has.
		Path *string `json:"path"`
		Mode string  `json:"mode"` // "steer": stop what runs and do this instead
	} `json:"axon"`
	Traceparent string `json:"traceparent"`
}

func oursIn(meta json.RawMessage) (o ours) {
	_ = json.Unmarshal(meta, &o)
	return o
}

// start opens the session kept at path, or a new one when path is empty.
func (s *Server) start(o acp.Open, path string) (*session, error) {
	s.opening.Lock()
	defer s.opening.Unlock()
	l := s.Launch
	l.Cwd = o.Cwd
	if fi, err := os.Stat(l.Cwd); l.Cwd != "" && (err != nil || !fi.IsDir()) {
		return nil, acp.Invalid(errors.New(l.Cwd + " is not a folder"))
	}
	l.Cfg.MCPServers = slices.Clone(l.Cfg.MCPServers)
	for _, m := range o.MCPServers {
		srv := config.MCPServer{Command: m.Command, Args: m.Args}
		for _, v := range m.Env {
			srv.Env = append(srv.Env, v.Name+"="+v.Value)
		}
		l.Cfg.MCPServers = append(l.Cfg.MCPServers, srv)
	}
	if own := oursIn(o.Meta).Axon.Path; path == "" && own != nil {
		if path = *own; path == "" && l.Given() == "" {
			path = files.Path(l.Settings)
		}
	}
	switch {
	case path != "":
		l = l.KeptAt(path)
		l.Fresh = false
	case l.Given() != "":
		path = l.Given() // the one session this process was given
	default:
		path = files.NewPath(l.Settings, l.Cwd)
		l = l.KeptAt(path)
		l.Fresh = true
	}
	for _, one := range s.all() {
		if one.path == path {
			return one, nil
		}
	}
	stopLive, err := l.GoLive(path)
	if err != nil {
		return nil, err
	}
	one, err := newSession(s, l, path, stopLive)
	if err != nil {
		stopLive(map[string][]byte{})
		return nil, err
	}
	s.know(one.id, one)
	return one, nil
}

// link is one window's connection.
type link struct {
	*acp.Conn
	srv  *Server
	ours bool // it understands what Axon adds to ACP

	mu  sync.Mutex
	far map[string]*acp.Agent // sessions of this window that run in another process
}

func (k *link) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if len(params) == 0 || string(params) == "null" {
		params = json.RawMessage("{}")
	}
	var at struct {
		SessionID string          `json:"sessionId"`
		Meta      json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(params, &at); err != nil {
		return nil, acp.Invalid(err)
	}
	switch method {
	case acp.MethodInitialize:
		return k.hello(params)
	case "authenticate", "session/set_mode":
		return struct{}{}, nil
	case acp.MethodNew, acp.MethodLoad, acp.MethodResume:
		var o acp.Open
		if err := json.Unmarshal(params, &o); err != nil {
			return nil, acp.Invalid(err)
		}
		return acp.Later(func() (any, error) { return k.open(ctx, method, o) }), nil
	case acp.MethodList:
		return acp.Later(func() (any, error) { return k.list(params) }), nil
	}

	if method == "session/cancel" || method == acp.MethodPrompt || method == acp.MethodClose ||
		method == acp.MethodSetOption || len(method) > 6 && method[:6] == "_axon/" {
		if peer := k.peer(at.SessionID); peer != nil {
			return k.relay(ctx, peer, at.SessionID, method, params)
		}
		one := k.srv.get(at.SessionID)
		if one == nil {
			if method == acp.MethodClose || method == acp.MethodCancel {
				return struct{}{}, nil
			}
			return nil, acp.Invalid(errors.New("unknown session"))
		}
		return one.handle(ctx, k, method, params)
	}
	return nil, acp.NoMethod(method)
}

func (k *link) hello(params json.RawMessage) (any, error) {
	var hi struct {
		Caps struct {
			Meta struct {
				Axon *struct{} `json:"axon"`
			} `json:"_meta"`
		} `json:"clientCapabilities"`
	}
	if err := json.Unmarshal(params, &hi); err != nil {
		return nil, acp.Invalid(err)
	}
	k.ours = hi.Caps.Meta.Axon != nil
	return map[string]any{
		"protocolVersion": 1,
		"agentInfo":       acp.Info{Name: "axon", Title: "Axon Coder", Version: host.Version},
		"authMethods":     []any{},
		"agentCapabilities": map[string]any{
			"loadSession":         true,
			"_meta":               map[string]any{"axon": struct{}{}},
			"promptCapabilities":  map[string]any{"image": true, "embeddedContext": true},
			"sessionCapabilities": map[string]any{"list": struct{}{}, "resume": struct{}{}, "close": struct{}{}},
		},
	}, nil
}

func (k *link) list(params json.RawMessage) (any, error) {
	var ask struct {
		Cwd string `json:"cwd"`
	}
	_ = json.Unmarshal(params, &ask)
	all, err := k.srv.saved()
	if err != nil {
		return nil, err
	}
	out := []acp.Session{}
	for _, m := range all {
		if m.ID == "" || ask.Cwd != "" && !sameFolder(ask.Cwd, m.Cwd) {
			continue
		}
		about, _ := json.Marshal(map[string]any{"axon": map[string]any{
			"path": m.Path, "turn": m.Turn, "started_at": m.StartedAt, "live": host.LiveOwner(m.Path) != 0,
		}})
		out = append(out, acp.Session{ID: m.ID, Cwd: m.Cwd, Title: m.Title, UpdatedAt: m.UpdatedAt.UTC().Format(time.RFC3339), Meta: about})
	}
	return map[string]any{"sessions": out}, nil
}

func sameFolder(a, b string) bool {
	if a == b {
		return true
	}
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// open gives the window a session, whichever process it runs in.
func (k *link) open(ctx context.Context, method string, o acp.Open) (any, error) {
	if method == acp.MethodNew {
		one, err := k.srv.start(o, "")
		if own := oursIn(o.Meta).Axon.Path; errors.Is(err, host.ErrSessionInUse) && own != nil {
			path := *own
			if path == "" {
				path = files.Path(k.srv.Launch.Settings)
				o.Meta, _ = json.Marshal(map[string]any{"axon": map[string]any{"path": path}})
			}
			if back, far := k.openFar(ctx, method, o, path); far == nil {
				return back, nil
			}
		}
		if err != nil {
			return nil, err
		}
		return one.attach(k, one.id, false)
	}
	if one := k.srv.get(o.SessionID); one != nil {
		k.drop(o.SessionID)
		return one.attach(k, o.SessionID, method == acp.MethodLoad)
	}
	path := ""
	if own := oursIn(o.Meta).Axon.Path; own != nil {
		path = *own
	}
	if path == "" {
		all, err := k.srv.saved()
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(all, func(m axon.SessionMeta) bool { return m.ID == o.SessionID })
		if i < 0 {
			return nil, acp.Invalid(errors.New("unknown session"))
		}
		path = all[i].Path
		if o.Cwd == "" {
			o.Cwd = all[i].Cwd
		}
	}
	// A process on its way out may let go of the session while we ask it.
	for try := 0; ; try++ {
		one, err := k.srv.start(o, path)
		if err == nil {
			k.srv.know(o.SessionID, one)
			k.drop(o.SessionID)
			return one.attach(k, o.SessionID, method == acp.MethodLoad)
		}
		if !errors.Is(err, host.ErrSessionInUse) {
			return nil, err
		}
		back, far := k.openFar(ctx, method, o, path)
		if far == nil {
			return back, nil
		}
		if try == 20 || ctx.Err() != nil {
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// leave lets go of everything the window looked at.
func (k *link) leave() {
	for _, one := range k.srv.all() {
		one.detach(k)
	}
	k.mu.Lock()
	far := k.far
	k.far = nil
	k.mu.Unlock()
	for _, peer := range far {
		peer.Hangup()
	}
}
