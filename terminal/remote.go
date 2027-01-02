package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/view"
	"github.com/atakang7/axon/v2/terminal/ui"
)

// remote is the agent behind this window: a process of its own that the daemon
// started. It is asked over ACP, and comes back when the daemon was replaced.
type remote struct {
	ctx  context.Context
	dial func(context.Context) (io.ReadWriteCloser, error)
	emit func(context.Context, view.Event)
	cwd  string

	mu    sync.Mutex
	conn  *acp.Agent
	id    string
	last  view.State
	ended chan struct{} // told when the agent is idle again
}

var _ ui.Agent = (*remote)(nil)

// openRemote opens the session called resume, or this folder's when there is
// none of that name. With fresh it starts over, and the old one is set aside.
func openRemote(r *remote, resume string, fresh bool) error {
	r.ended = make(chan struct{}, 1)
	if err := r.connect(); err != nil {
		return err
	}
	if resume != "" {
		if _, err := r.open(acp.MethodResume, resume, r.cwd, false); err == nil {
			return nil
		}
	}
	if _, err := r.open(acp.MethodNew, "", r.cwd, fresh); err != nil {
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
	ab := newACPBridge(r.emit)
	conn, err := acp.Dial(r.ctx, rw, acp.Window{
		Info: acp.Info{Name: "axon-terminal", Version: Version},
		Meta: json.RawMessage(`{"axon":{}}`),
		Update: func(id string, u acp.Update) {
			r.heard(u)
			ab.update(id, u)
		},
		Extra: func(method string, params json.RawMessage) {
			if method == view.MethodState {
				var news struct {
					State *view.State `json:"state"`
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
func (r *remote) open(method, id, cwd string, fresh bool) (busy bool, err error) {
	ask := acp.Open{SessionID: id, Cwd: cwd, MCPServers: []acp.MCPServer{}}
	if method == acp.MethodNew { // "" is the one session every folder has
		ask.Meta, _ = json.Marshal(map[string]any{"axon": map[string]any{"path": "", "fresh": fresh}})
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
			Busy     bool        `json:"busy"`
			State    *view.State `json:"state"`
			Warnings []string    `json:"warnings"`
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
func (r *remote) show(s *view.State) {
	if s == nil {
		return
	}
	r.mu.Lock()
	r.last = *s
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
	if u.Kind == acp.UpdateInfo {
		if u.Title != "" {
			r.last.Session.Title = u.Title
		}
		return
	}
	r.last.Todos = nil
	for _, e := range u.Entries {
		r.last.Todos = append(r.last.Todos, view.Todo{Content: e.Content, Status: e.Status})
	}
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
	busy, err = r.open(acp.MethodResume, id, r.State().Session.Cwd, false)
	if err == nil {
		r.emit(r.ctx, view.Event{Kind: view.KindInfo, Text: "reconnected to the agent"})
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
			State *view.State     `json:"state"`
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
		turn := r.State().Session.Turn
		var done acp.Done
		err := conn.Call(ctx, acp.MethodPrompt, acp.Prompt{SessionID: id, Prompt: []acp.Block{acp.Text(input)}}, &done)
		switch {
		case err == nil && done.StopReason == acp.StopCancelled:
			return view.ErrInterrupted
		case err == nil && done.StopReason == acp.StopMaxTurns:
			return errors.New("stopped: that took more steps than one prompt may")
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
					idle = r.State().Session.Turn > turn
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		if r.State().Session.Turn > turn {
			return nil // it got the message and finished without us
		}
	}
}

func (r *remote) Interrupt() {
	conn, id := r.line()
	_ = conn.Cancel(id)
}

func (r *remote) State() view.State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

// background reports whether the agent has commands running that would end
// with it.
func (r *remote) background() bool {
	if r.order("get_state", nil, nil) != nil {
		return true
	}
	return r.State().Background
}

func (r *remote) Context() (snap view.ContextSnapshot, err error) {
	err = r.order("context", nil, &snap)
	return snap, err
}

func (r *remote) Reset() error { return r.order("reset", nil, nil) }

func (r *remote) Undo() (string, error) {
	if len(r.State().Session.Edits) == 0 {
		return "", nil
	}
	var back struct {
		Path string `json:"path"`
	}
	err := r.order("undo", nil, &back)
	return back.Path, err
}

func (r *remote) Cd(path string) (string, error) {
	err := r.order("change_cwd", map[string]any{"path": path}, nil)
	return r.State().Session.Cwd, err
}

// kept is what Axon adds to a listed session.
func kept(s acp.Session) (m view.SessionMeta) {
	var meta struct {
		Axon struct {
			Path      string    `json:"path"`
			Turn      int       `json:"turn"`
			StartedAt time.Time `json:"started_at"`
		} `json:"axon"`
	}
	_ = json.Unmarshal(s.Meta, &meta)
	m = view.SessionMeta{ID: s.ID, Cwd: s.Cwd, Title: s.Title, Path: meta.Axon.Path, Turn: meta.Axon.Turn, StartedAt: meta.Axon.StartedAt}
	m.UpdatedAt, _ = time.Parse(time.RFC3339, s.UpdatedAt)
	return m
}

func (r *remote) Sessions() []view.SessionMeta {
	conn, _ := r.line()
	all, err := conn.Sessions(r.ctx, "")
	if errors.Is(err, acp.ErrClosed) {
		if _, err = r.again(); err == nil {
			conn, _ = r.line()
			all, _ = conn.Sessions(r.ctx, "")
		}
	}
	current := filepath.Clean(r.State().Session.Path)
	out := make([]view.SessionMeta, 0, len(all))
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
		if _, err := r.open(acp.MethodResume, m.ID, m.Cwd, false); err != nil {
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

func (r *remote) SetPruneMode(mode view.PruneMode) error {
	return r.order("set_prune_mode", map[string]any{"mode": mode}, nil)
}

func (r *remote) SetContextLimit(tokens int) error {
	return r.order("set_context_limit", map[string]any{"tokens": tokens}, nil)
}

func (r *remote) SetRoute(route string) error {
	return r.order("select_route", map[string]any{"route": route}, nil)
}

func (r *remote) SetModelOpts(o view.ModelOpts) error {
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

func (r *remote) SetFavorite(model string, on bool) error {
	return r.order("favorite", map[string]any{"model": model, "on": on}, nil)
}

func (r *remote) SetMentor(on bool, site string, maximizer *bool) error {
	return r.order("set_mentor", map[string]any{"on": on, "provider": site, "maximizer": maximizer}, nil)
}

func (r *remote) SetBrowser(on bool) error {
	return r.order("set_browser", map[string]any{"on": on}, nil)
}

// Models lists what /model offers: the models set up, then the provider's
// catalog when there is one. Without it the models set up still work.
func (r *remote) Models(query string, freeOnly bool) ([]ui.CatalogItem, error) {
	state := r.State()
	var out []ui.CatalogItem
	seen := map[string]bool{}
	add := func(item ui.CatalogItem) {
		if name := item.Provider + "/" + item.ID; !seen[name] {
			seen[name] = true
			item.Favorite = slices.Contains(state.Favorites, item.ID)
			out = append(out, item)
		}
	}
	if !freeOnly {
		for _, name := range slices.Sorted(maps.Keys(state.Providers)) {
			for _, id := range slices.Sorted(slices.Values(state.Providers[name])) {
				if strings.Contains(strings.ToLower(name+"/"+id), strings.ToLower(query)) {
					add(ui.CatalogItem{Provider: name, ID: id, Name: id})
				}
			}
		}
	}
	filter := ""
	if freeOnly {
		filter = "free"
	}
	var back view.Models
	if r.order("models", map[string]any{"query": query, "filter": filter}, &back) != nil || back.Provider == "" {
		return out, nil
	}
	free := map[string]bool{}
	for _, m := range back.Free {
		free[m.ID] = true
	}
	for _, m := range back.Models[:min(len(back.Models), 300)] {
		add(ui.CatalogItem{Provider: back.Provider, ID: m.ID, Name: m.Name, Context: m.Context,
			PromptPrice: m.Prompt, CompletionPrice: m.Completion, Tools: m.Tools, Vision: m.Vision, Free: free[m.ID]})
	}
	return out, nil
}

func (r *remote) Endpoints(model string) ([]ui.RouteOption, error) {
	var back view.Endpoints
	if err := r.order("endpoints", map[string]any{"model": model}, &back); err != nil {
		return nil, err
	}
	out := make([]ui.RouteOption, 0, len(back.Endpoints))
	for _, e := range back.Endpoints {
		out = append(out, ui.RouteOption{Tag: e.Tag, ProviderName: e.Provider, Context: e.Context,
			PromptPrice: e.Prompt, CompletionPrice: e.Completion, Throughput: e.Speed})
	}
	return out, nil
}
