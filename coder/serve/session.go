package serve

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/coder/host"
	axon "github.com/atakang7/axon/v2/runtime"
)

// codeEnded answers a window whose session is no longer in this process.
const codeEnded = -32001

var errBusy = errors.New("Stop the active turn before changing the session")

// session is one agent at work and the windows that look at it. Its turns run
// one after another, whoever asked for them.
type session struct {
	controls
	srv      *Server
	launch   host.Launch
	id       string // the one it began with
	path     string
	stopLive func(map[string][]byte)
	start    time.Time

	mu      sync.Mutex
	rest    *sync.Cond       // signalled when nothing runs any more
	windows map[*link]string // each with the id it knows the session by
	queue   []*job
	running *job
	busy    bool // a turn or a command is running
	closed  bool
	early   []map[string]any // events from before any window looked
	met     bool             // a window has looked
	title   string
	cost    float64
	failed  error // how the last turn went

	// What a window that comes in during a turn is told: the conversation up
	// to the turn, which only the agent may read while it works, and what
	// happened since.
	past     []axon.Msg
	since    []acp.Update
	shown    map[string]any
	streamed bool // the message now being written has already been sent
}

type job struct {
	from   *link
	text   string
	images []string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	stop   string
	res    axon.StepResult
	err    error
	state  map[string]any
}

func newSession(s *Server, l host.Launch, path string, stopLive func(map[string][]byte)) (*session, error) {
	one := &session{srv: s, launch: l, path: path, stopLive: stopLive, start: time.Now(), windows: map[*link]string{}}
	one.rest = sync.NewCond(&one.mu)
	watch := l.Watch
	l.Watch = func(a axon.Activity) {
		one.watch(a)
		if watch != nil {
			watch(a)
		}
	}
	agent, err := host.NewAgent(l, one.emit, s.Limit)
	if err != nil {
		return nil, err
	}
	// An agent whose sessions are not saved has no path.
	if kept := agent.SessionPath(); kept != "" && kept != path {
		agent.Close()
		return nil, errors.New("this axon was given one session to work on: " + agent.SessionPath())
	}
	one.controls = controls{
		agent: agent, cfg: l.Cfg, settings: l.Settings, prefs: host.LoadModelPrefs(),
		route: l.Settings.Providers[l.Cfg.Provider].Models[l.Cfg.ModelName].Route,
	}
	one.id = agent.Session().ID
	return one, nil
}

// close lets the work in hand finish, then ends the session.
func (one *session) close() {
	one.mu.Lock()
	if one.closed {
		one.mu.Unlock()
		return
	}
	for one.busy {
		one.rest.Wait()
	}
	one.closed = true
	failed := one.failed
	one.mu.Unlock()
	host.CloseRun(one.launch, one.agent, one.stopLive, one.start, failed)
}

func (one *session) handle(ctx context.Context, k *link, method string, params json.RawMessage) (any, error) {
	switch method {
	case acp.MethodCancel:
		one.cancel()
		return nil, nil
	case acp.MethodClose:
		return acp.Later(func() (any, error) {
			if one.detach(k) == 0 {
				one.cancel()
				one.close()
				one.srv.forget(one)
			}
			return struct{}{}, nil
		}), nil
	case acp.MethodPrompt:
		return one.prompt(ctx, k, params)
	case acp.MethodSetOption:
		var set struct {
			ID    string `json:"configId"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(params, &set); err != nil {
			return nil, acp.Invalid(err)
		}
		r, err := optionOrder(set.ID, set.Value)
		if err != nil {
			return nil, err
		}
		return acp.Later(func() (any, error) {
			if _, _, err := one.command(r); err != nil {
				return nil, err
			}
			one.mu.Lock()
			defer one.mu.Unlock()
			return map[string]any{"configOptions": one.shown["options"]}, nil
		}), nil
	}
	r := order{Type: method[len("_axon/"):]}
	if err := json.Unmarshal(params, &r); err != nil {
		return nil, acp.Invalid(err)
	}
	return acp.Later(func() (any, error) {
		reply, state, err := one.command(r)
		if err != nil {
			return nil, err
		}
		return map[string]any{"data": reply, "state": state}, nil
	}), nil
}

// command runs one of our own commands while no turn runs.
func (one *session) command(r order) (reply any, state map[string]any, err error) {
	one.mu.Lock()
	if one.closed {
		one.mu.Unlock()
		return nil, nil, &acp.Error{Code: codeEnded, Message: "the session has ended"}
	}
	if one.busy {
		one.mu.Unlock()
		return nil, nil, errBusy
	}
	one.busy = true
	one.mu.Unlock()

	reply, err = one.controls.command(r)
	id := one.agent.Session().ID
	if err == nil {
		one.srv.know(id, one)
	}
	state = one.look()
	one.mu.Lock()
	defer one.mu.Unlock()
	one.shown = state
	if err == nil && changes[r.Type] {
		one.tell(acp.Update{Kind: acp.UpdateOptions, Options: state["options"].([]acp.Option)}, nil)
		one.tellOurs("_axon/state", map[string]any{"state": state})
	}
	one.next()
	return reply, state, err
}

// look is the state shown to our windows. Only while the session is idle.
func (one *session) look() map[string]any {
	state := one.controls.state()
	state["options"] = one.controls.options()
	return state
}

func (one *session) prompt(ctx context.Context, k *link, params json.RawMessage) (any, error) {
	var p acp.Prompt
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, acp.Invalid(err)
	}
	text, images, err := one.input(p.Prompt)
	if err != nil {
		return nil, acp.Invalid(err)
	}
	extra := oursIn(p.Meta)
	if extra.Traceparent != "" {
		ctx = axon.WithTraceparent(ctx, extra.Traceparent)
	}
	j := &job{from: k, text: text, images: images, done: make(chan struct{})}
	j.ctx, j.cancel = context.WithCancel(ctx)

	one.mu.Lock()
	defer one.mu.Unlock()
	if one.closed {
		return nil, &acp.Error{Code: codeEnded, Message: "the session has ended"}
	}
	if extra.Axon.Mode == "steer" {
		one.queue = slices.Insert(one.queue, 0, j)
		if one.running != nil {
			one.running.cancel()
			one.agent.Interrupt()
		}
	} else {
		one.queue = append(one.queue, j)
	}
	if !one.busy {
		one.next()
	}
	return acp.Later(func() (any, error) {
		<-j.done
		if j.err != nil {
			return nil, j.err
		}
		d := acp.Done{StopReason: j.stop}
		if k.ours {
			d.Meta, _ = json.Marshal(map[string]any{"axon": map[string]any{"state": j.state}})
		}
		return d, nil
	}), nil
}

func (one *session) askVoice(ctx context.Context, text string) (axon.StepResult, error) {
	j := &job{text: text, done: make(chan struct{})}
	j.ctx, j.cancel = context.WithCancel(ctx)

	one.mu.Lock()
	if one.closed {
		one.mu.Unlock()
		return axon.StepResult{}, &acp.Error{Code: codeEnded, Message: "the session has ended"}
	}
	one.tellOurs("_axon/event", map[string]any{"event": eventOf(axon.Event{Kind: axon.KindInfo, Text: "Axon Voice: " + text})})
	one.queue = append(one.queue, j)
	if !one.busy {
		one.next()
	}
	one.mu.Unlock()

	<-j.done
	return j.res, j.err
}

func (one *session) working() bool {
	one.mu.Lock()
	defer one.mu.Unlock()
	return one.busy
}

// cancel stops what runs and everything that waits.
func (one *session) cancel() {
	one.mu.Lock()
	defer one.mu.Unlock()
	for _, j := range one.queue {
		j.stop = acp.StopCancelled
		j.cancel()
		close(j.done)
	}
	one.queue = nil
	if one.running != nil {
		one.running.cancel()
		one.agent.Interrupt()
	}
}

// next starts the turn that waited longest. Called with mu held, by whoever
// just finished or found nothing running.
func (one *session) next() {
	if len(one.queue) == 0 {
		one.busy, one.running = false, nil
		one.rest.Broadcast()
		return
	}
	j := one.queue[0]
	one.queue = one.queue[1:]
	one.busy, one.running = true, j
	one.past = slices.Clone(one.agent.Session().Messages)
	one.since = nil
	one.streamed = false
	one.shown = one.look()
	one.tell(acp.Said(acp.UpdateUser, j.text), j.from)
	one.tellOurs("_axon/state", map[string]any{"busy": true})
	go one.run(j)
}

func (one *session) run(j *job) {
	res, err := one.agent.StepWithImages(j.ctx, j.text, j.images)
	j.cancel()
	state := one.look()

	one.mu.Lock()
	defer one.mu.Unlock()
	one.past, one.since, one.shown, one.failed = nil, nil, state, err
	j.res = res
	about := map[string]any{"busy": false, "state": state}
	switch {
	case errors.Is(err, axon.ErrInterrupted) || errors.Is(err, context.Canceled):
		j.stop, one.failed = acp.StopCancelled, nil
		about["interrupted"] = true
	case errors.Is(err, axon.ErrMaxIterations):
		j.stop = acp.StopMaxTurns
		about["error"] = err.Error()
	case err != nil:
		j.err = err
		about["error"] = err.Error()
	default:
		j.stop = acp.StopEndTurn
	}
	j.state = state
	one.tellOurs("_axon/state", about)
	close(j.done)
	one.next()
}

// attach lets the window look at the session, which it knows by id. With
// replay it is told what was said so far.
func (one *session) attach(k *link, id string, replay bool) (any, error) {
	one.mu.Lock()
	defer one.mu.Unlock()
	if one.closed {
		return nil, &acp.Error{Code: codeEnded, Message: "the session has ended"}
	}
	past := one.past
	if !one.busy {
		past = one.agent.Session().Messages
		one.shown = one.look()
	}
	if replay {
		for _, u := range replayOf(past) {
			_ = k.Notify(acp.MethodUpdate, news{id, u})
		}
		if todos, _ := one.shown["todos"].([]axon.Todo); len(todos) > 0 {
			_ = k.Notify(acp.MethodUpdate, news{id, planOf(todos)})
		}
		for _, u := range one.since {
			_ = k.Notify(acp.MethodUpdate, news{id, u})
		}
	}
	one.windows[k] = id
	one.met = true
	if k.ours {
		for _, ev := range one.early {
			one.tellOurs("_axon/event", ev)
		}
		one.early = nil
	}
	back := acp.Opened{SessionID: id, Options: one.controls.options()}
	if k.ours {
		back.Meta, _ = json.Marshal(map[string]any{"axon": map[string]any{
			"path": one.path, "busy": one.running != nil, "state": one.shown, "warnings": one.cfg.Warnings,
		}})
	}
	return back, nil
}

// detach returns how many windows are left.
func (one *session) detach(k *link) int {
	one.mu.Lock()
	defer one.mu.Unlock()
	delete(one.windows, k)
	return len(one.windows)
}

// news is the message an update travels in.
type news struct {
	SessionID string     `json:"sessionId"`
	Update    acp.Update `json:"update"`
}

// tell passes an update on to every window but one, and keeps it for a window
// that comes in during the turn. Called with mu held.
func (one *session) tell(u acp.Update, but *link) {
	if one.running != nil {
		if n := len(one.since); n > 0 && one.since[n-1].Kind == u.Kind && u.Content != nil && u.ToolCallID == "" {
			one.since[n-1] = acp.Said(u.Kind, one.since[n-1].Text()+u.Text())
		} else {
			one.since = append(one.since, u)
		}
	}
	for k, id := range one.windows {
		if k != but {
			_ = k.Notify(acp.MethodUpdate, news{id, u})
		}
	}
}

// tellOurs tells windows of ours something ACP has no word for.
func (one *session) tellOurs(method string, what map[string]any) {
	for k, id := range one.windows {
		if k.ours {
			what["sessionId"] = id
			_ = k.Notify(method, what)
		}
	}
}

func (one *session) watch(a axon.Activity) {
	one.mu.Lock()
	defer one.mu.Unlock()
	one.cost = a.Cost
	if a.Title != one.title {
		one.title = a.Title
		one.tell(acp.Update{Kind: acp.UpdateInfo, Title: a.Title, UpdatedAt: time.Now().UTC().Format(time.RFC3339)}, nil)
	}
}

// emit turns what the agent does into updates.
func (one *session) emit(_ context.Context, e axon.Event) {
	var todos []axon.Todo
	if e.Kind == axon.KindToolResult && e.Tool != nil && e.Tool.Name == "todo_write" && one.agent != nil {
		todos = slices.Clone(one.agent.Session().Todos)
	}
	one.mu.Lock()
	defer one.mu.Unlock()
	switch e.Kind {
	case axon.KindToken:
		if e.Text != "" {
			one.streamed = true
			one.tell(acp.Said(acp.UpdateAgent, e.Text), nil)
		}
		return
	case axon.KindAssistantEnd:
		// A model that does not stream says everything here.
		if e.Text != "" && !one.streamed {
			one.tell(acp.Said(acp.UpdateAgent, e.Text), nil)
		}
		one.streamed = false
	case axon.KindReasoning:
		if e.Text != "" {
			one.tell(acp.Said(acp.UpdateThought, e.Text), nil)
		}
		return
	case axon.KindToolCall:
		if e.Tool != nil {
			one.tell(called(e.Tool.ID, e.Tool.Name, string(e.Tool.Args)), nil)
		}
	case axon.KindToolResult:
		if e.Tool != nil {
			one.tell(returned(e.Tool.ID, e.Tool.Result, false), nil)
		}
	case axon.KindToolError:
		if e.Tool != nil {
			msg := "tool failed"
			if e.Err != nil {
				msg = e.Err.Error()
			}
			one.tell(returned(e.Tool.ID, msg, true), nil)
		}
	case axon.KindUsage:
		if e.Usage != nil {
			one.tell(acp.Update{
				Kind: acp.UpdateUsage, Used: e.Usage.PromptTokens + e.Usage.CompletionTokens,
				Size: one.settings.Model.Limit().Resolved(), Cost: &acp.Cost{Amount: one.cost, Currency: "USD"},
			}, nil)
		}
	}
	if todos != nil {
		one.tell(planOf(todos), nil)
	}
	ev := map[string]any{"event": eventOf(e)}
	if !one.met && (e.Kind == axon.KindInfo || e.Kind == axon.KindError) {
		one.early = append(one.early, ev)
	}
	one.tellOurs("_axon/event", ev)
}

// eventOf is the event as the agent saw it, for a window that shows more than
// ACP can say. What the updates already carry in full is left out.
func eventOf(e axon.Event) map[string]any {
	ev := map[string]any{"kind": e.Kind.String(), "turn": e.Turn, "time": e.Time}
	if e.Text != "" {
		ev["text"] = e.Text
	}
	if t := e.Tool; t != nil {
		ev["tool"] = map[string]any{"ID": t.ID, "Name": t.Name, "ArgsDelta": t.ArgsDelta, "BlockID": t.BlockID}
	}
	if e.Prune != nil {
		ev["prune"] = e.Prune
	}
	if e.Usage != nil {
		ev["usage"] = e.Usage
	}
	if e.Session != nil {
		ev["session"] = e.Session
	}
	if e.Err != nil {
		ev["error"] = e.Err.Error()
	}
	return ev
}
