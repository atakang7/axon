package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/coder/host"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/terminal/ui"
)

// remote is the agent behind this window: a process of its own that the daemon
// started. It is asked over ACP, and comes back when the daemon was replaced.
type remote struct {
	ctx    context.Context
	dial   func(context.Context) (io.ReadWriteCloser, error)
	bridge *ui.Bridge
	cwd    string

	mu    sync.Mutex
	conn  *acp.Agent
	id    string
	last  seen
	sess  *axon.Session // last as a session; replaced, never changed
	ended chan struct{} // told when the agent is idle again
}

var _ ui.Agent = (*remote)(nil)

// seen is what the agent shows of itself while it is idle.
type seen struct {
	Session struct {
		ID       string      `json:"id"`
		Path     string      `json:"path"`
		Cwd      string      `json:"cwd"`
		Title    string      `json:"title"`
		Turn     int         `json:"turn"`
		Messages int         `json:"messages"`
		Edits    []axon.Edit `json:"edits"`
	} `json:"session"`
	Usage struct {
		Prompt     int     `json:"prompt"`
		Completion int     `json:"completion"`
		Cached     int     `json:"cached"`
		Requests   int     `json:"requests"`
		Cost       float64 `json:"cost"`
	} `json:"usage"`
	Goal       *axon.GoalView `json:"goal"`
	Todos      []axon.Todo    `json:"todos"`
	Background bool           `json:"background"`
}

// copy is the session as the screen knows one.
func (s *seen) copy() *axon.Session {
	in := s.Session
	sess := &axon.Session{ID: in.ID, Cwd: in.Cwd, Title: in.Title, Turn: in.Turn, Edits: in.Edits,
		Messages: make([]axon.Msg, in.Messages), Todos: s.Todos}
	sess.PromptTokens, sess.CompletionTokens, sess.CachedTokens = s.Usage.Prompt, s.Usage.Completion, s.Usage.Cached
	sess.Requests, sess.Cost = s.Usage.Requests, s.Usage.Cost
	return sess
}

// openRemote opens the session called resume, or the one at path when there is
// none of that name.
func openRemote(r *remote, resume, path string) error {
	r.ended = make(chan struct{}, 1)
	if err := r.connect(); err != nil {
		return err
	}
	if resume != "" {
		if _, err := r.open(acp.MethodResume, resume, r.cwd, ""); err == nil {
			return nil
		}
	}
	if _, err := r.open(acp.MethodNew, "", r.cwd, path); err != nil {
		r.hangup()
		return err
	}
	return nil
}

func (r *remote) connect() error {
	rw, err := r.dial(r.ctx)
	if err != nil {
		return err
	}
	ab := newACPBridge(r.bridge)
	conn, err := acp.Dial(r.ctx, rw, acp.Window{
		Info: acp.Info{Name: "axon-terminal", Version: host.Version},
		Meta: json.RawMessage(`{"axon":{}}`),
		Update: func(id string, u acp.Update) {
			r.heard(u)
			ab.update(id, u)
		},
		Extra: func(method string, params json.RawMessage) {
			if method == "_axon/state" {
				var news struct {
					State *seen `json:"state"`
				}
				if json.Unmarshal(params, &news) == nil {
					r.show(news.State)
				}
				return
			}
			ab.extra(method, params)
		},
	})
	if err != nil {
		_ = rw.Close()
		return err
	}
	r.mu.Lock()
	r.conn = conn
	r.mu.Unlock()
	return nil
}

// open reports whether the session is in the middle of a job.
func (r *remote) open(method, id, cwd, path string) (busy bool, err error) {
	ask := acp.Open{SessionID: id, Cwd: cwd, MCPServers: []acp.MCPServer{}}
	if method == acp.MethodNew { // "" is the one session every folder has
		ask.Meta, _ = json.Marshal(map[string]any{"axon": map[string]any{"path": path}})
	}
	var opened acp.Opened
	conn, _ := r.line()
	if err := conn.Call(r.ctx, method, ask, &opened); err != nil {
		return false, err
	}
	if opened.SessionID == "" {
		opened.SessionID = id
	}
	var meta struct {
		Axon struct {
			Busy     bool     `json:"busy"`
			State    *seen    `json:"state"`
			Warnings []string `json:"warnings"`
		} `json:"axon"`
	}
	_ = json.Unmarshal(opened.Meta, &meta)
	r.mu.Lock()
	r.id = opened.SessionID
	r.mu.Unlock()
	r.show(meta.Axon.State)
	return meta.Axon.Busy, nil
}

func (r *remote) line() (*acp.Agent, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conn, r.id
}

// hangup leaves the agent to finish what it is doing.
func (r *remote) hangup() {
	if conn, _ := r.line(); conn != nil {
		conn.Hangup()
	}
}

// show takes in what an idle agent says about itself.
func (r *remote) show(s *seen) {
	if s == nil {
		return
	}
	r.mu.Lock()
	r.last, r.sess = *s, s.copy()
	r.mu.Unlock()
	select {
	case r.ended <- struct{}{}:
	default:
	}
}

// heard keeps the title and the todo list right while the agent works.
func (r *remote) heard(u acp.Update) {
	if u.Kind != acp.UpdatePlan && u.Kind != acp.UpdateInfo {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sess == nil {
		return
	}
	if u.Kind == acp.UpdateInfo {
		if u.Title == "" {
			return
		}
		r.last.Session.Title = u.Title
	} else {
		r.last.Todos = nil
		for _, e := range u.Entries {
			r.last.Todos = append(r.last.Todos, axon.Todo{Content: e.Content, Status: e.Status})
		}
	}
	r.sess = r.last.copy()
}

// again finds the session after the line broke, as when the daemon was
// replaced. The agent is another process and may still be at work.
func (r *remote) again() (busy bool, err error) {
	if r.ctx.Err() != nil {
		return false, r.ctx.Err()
	}
	if err := r.connect(); err != nil {
		return false, err
	}
	_, id := r.line()
	select {
	case <-r.ended:
	default:
	}
	busy, err = r.open(acp.MethodResume, id, r.Session().Cwd, "")
	if err == nil {
		r.bridge.Notice("reconnected to the agent")
	}
	return busy, err
}

// order runs one of Axon's own commands and fills in what it shows.
func (r *remote) order(name string, params map[string]any, data any) error {
	for try := 0; ; try++ {
		conn, id := r.line()
		ask := map[string]any{"sessionId": id}
		for k, v := range params {
			ask[k] = v
		}
		var back struct {
			Data  json.RawMessage `json:"data"`
			State *seen           `json:"state"`
		}
		ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
		err := conn.Call(ctx, "_axon/"+name, ask, &back)
		cancel()
		if errors.Is(err, acp.ErrClosed) && try == 0 {
			if _, err = r.again(); err == nil {
				continue
			}
		}
		if err != nil {
			return err
		}
		r.show(back.State)
		if data != nil && len(back.Data) > 0 {
			return json.Unmarshal(back.Data, data)
		}
		return nil
	}
}

func (r *remote) Step(ctx context.Context, input string) error {
	for try := 0; ; try++ {
		conn, id := r.line()
		turn := r.Session().Turn
		var done acp.Done
		err := conn.Call(ctx, acp.MethodPrompt, acp.Prompt{SessionID: id, Prompt: []acp.Block{acp.Text(input)}}, &done)
		switch {
		case err == nil && done.StopReason == acp.StopCancelled:
			return axon.ErrInterrupted
		case !errors.Is(err, acp.ErrClosed) || try > 0:
			return err
		}
		busy, err := r.again()
		if err != nil {
			return err
		}
		if busy {
			for idle := false; !idle; {
				// The state told on joining is from before the job.
				select {
				case <-r.ended:
					idle = r.Session().Turn > turn
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		if r.Session().Turn > turn {
			return nil // it got the message and finished without us
		}
	}
}

func (r *remote) Interrupt() {
	conn, id := r.line()
	_ = conn.Cancel(id)
}

func (r *remote) Session() *axon.Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sess
}

func (r *remote) SessionPath() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last.Session.Path
}

func (r *remote) Goal() *axon.GoalView {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last.Goal
}

// background reports whether the agent has commands running that would end
// with it.
func (r *remote) background() bool {
	if r.order("get_state", nil, nil) != nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last.Background
}

func (r *remote) Context() (snap axon.ContextSnapshot, err error) {
	return snap, r.order("context", nil, &snap)
}

func (r *remote) Reset() error { return r.order("reset", nil, nil) }

func (r *remote) Undo() (string, error) {
	if len(r.Session().Edits) == 0 {
		return "", nil
	}
	var back struct {
		Path string `json:"path"`
	}
	return back.Path, r.order("undo", nil, &back)
}

func (r *remote) Cd(path string) (string, error) {
	err := r.order("change_cwd", map[string]any{"path": path}, nil)
	return r.Session().Cwd, err
}

// kept is what Axon adds to a listed session.
func kept(s acp.Session) (m axon.SessionMeta) {
	var meta struct {
		Axon struct {
			Path      string    `json:"path"`
			Turn      int       `json:"turn"`
			StartedAt time.Time `json:"started_at"`
		} `json:"axon"`
	}
	_ = json.Unmarshal(s.Meta, &meta)
	m = axon.SessionMeta{ID: s.ID, Cwd: s.Cwd, Title: s.Title, Path: meta.Axon.Path, Turn: meta.Axon.Turn, StartedAt: meta.Axon.StartedAt}
	m.UpdatedAt, _ = time.Parse(time.RFC3339, s.UpdatedAt)
	return m
}

func (r *remote) Sessions() []axon.SessionMeta {
	conn, _ := r.line()
	all, err := conn.Sessions(r.ctx, "")
	if errors.Is(err, acp.ErrClosed) {
		if _, err = r.again(); err == nil {
			conn, _ = r.line()
			all, _ = conn.Sessions(r.ctx, "")
		}
	}
	current := filepath.Clean(r.SessionPath())
	out := make([]axon.SessionMeta, 0, len(all))
	for _, s := range all {
		m := kept(s)
		m.Current = m.Path != "" && filepath.Clean(m.Path) == current
		out = append(out, m)
	}
	return out
}

func (r *remote) SwitchSession(path string) error {
	conn, old := r.line()
	for _, m := range r.Sessions() {
		if m.Path != path {
			continue
		}
		if _, err := r.open(acp.MethodResume, m.ID, m.Cwd, ""); err != nil {
			return err
		}
		if _, now := r.line(); now != old {
			_ = conn.CloseSession(r.ctx, old)
		}
		return nil
	}
	return errors.New("that session is no longer there")
}

func (r *remote) SetModel(provider, model string) error {
	return r.order("select_model", map[string]any{"provider": provider, "model": model}, nil)
}

func (r *remote) SetPrunerModel(provider, model string) error {
	return r.order("select_pruner", map[string]any{"provider": provider, "model": model}, nil)
}

func (r *remote) SetExplorerModel(provider, model string) error {
	return r.order("select_explorer", map[string]any{"provider": provider, "model": model}, nil)
}

func (r *remote) SetPruneMode(mode axon.PruneMode) error {
	return r.order("set_prune_mode", map[string]any{"mode": mode}, nil)
}

func (r *remote) SetContextLimit(tokens int) error {
	return r.order("set_context_limit", map[string]any{"tokens": tokens}, nil)
}

func (r *remote) setRoute(route string) error {
	return r.order("select_route", map[string]any{"route": route}, nil)
}

func (r *remote) setOpts(o host.ModelOpts) error {
	if o.ReasoningEffort != nil {
		if err := r.order("set_reasoning_effort", map[string]any{"reasoning_effort": *o.ReasoningEffort}, nil); err != nil {
			return err
		}
	}
	if o.Temperature == nil && !o.ClearTemp && len(o.Options) == 0 {
		return nil
	}
	return r.order("set_model_opts", map[string]any{"temperature": o.Temperature, "clear_temperature": o.ClearTemp, "options": o.Options}, nil)
}
