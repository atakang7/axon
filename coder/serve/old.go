package serve

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"sync"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/coder/host"
)

// RunOld answers the one-line messages windows used before ACP: Axon Web Embed
// still sends them, and so does a VS Code window that was open during an
// update. It only translates; delete it once Axon Web Embed speaks ACP.
func RunOld(l host.Launch) error {
	path := l.Given()
	_ = os.Unsetenv("AXON_SESSION_PATH") // the window may switch to another one
	s := New(context.Background(), l)
	s.Listen()
	s.WatchVoice()
	here, there := net.Pipe()
	served := make(chan struct{})
	go func() { defer close(served); _ = s.Serve(there) }()
	o := &old{srv: s, out: os.Stdout, args: map[string]json.RawMessage{}}
	agent, err := acp.Dial(context.Background(), here, acp.Window{
		Info: acp.Info{Name: "axon-stdio", Version: host.Version}, Meta: json.RawMessage(`{"axon":{}}`),
		Update: o.update, Extra: o.extra,
	})
	if err == nil {
		o.agent = agent
		var warnings []string
		if warnings, err = o.open(path); err == nil {
			o.write(map[string]any{"type": "ready", "state": o.full(o.state, false)})
			for _, w := range warnings {
				o.write(map[string]any{"type": "notice", "text": w})
			}
			err = o.read(os.Stdin)
			_ = agent.Cancel(o.session)
		}
		go agent.Hangup()
		<-served
	}
	s.Close()
	return err
}

type old struct {
	srv   *Server
	agent *acp.Agent

	mu      sync.Mutex
	out     io.Writer
	session string
	state   map[string]any
	args    map[string]json.RawMessage // of calls, until their event comes
}

func (o *old) write(v map[string]any) {
	line, err := json.Marshal(v)
	if err != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = o.out.Write(append(line, '\n'))
}

func (o *old) open(path string) (warnings []string, err error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	meta, _ := json.Marshal(map[string]any{"axon": map[string]any{"path": path}})
	var back acp.Opened
	if err := o.agent.Call(context.Background(), acp.MethodNew, acp.Open{Cwd: cwd, MCPServers: []acp.MCPServer{}, Meta: meta}, &back); err != nil {
		return nil, err
	}
	var about struct {
		Axon struct {
			State    map[string]any `json:"state"`
			Warnings []string       `json:"warnings"`
		} `json:"axon"`
	}
	err = json.Unmarshal(back.Meta, &about)
	o.mu.Lock()
	o.session, o.state = back.SessionID, about.Axon.State
	o.mu.Unlock()
	return about.Axon.Warnings, err
}

// full is the state with what it held before ACP had a word of its own for it.
func (o *old) full(state map[string]any, busy bool) map[string]any {
	if state == nil {
		return nil
	}
	now, _ := state["session"].(map[string]any)
	saved, _ := o.srv.saved()
	items := []map[string]any{}
	for _, m := range saved {
		items = append(items, map[string]any{
			"id": m.ID, "path": m.Path, "cwd": m.Cwd, "title": m.Title, "turn": m.Turn,
			"started_at": m.StartedAt, "updated_at": m.UpdatedAt, "current": now != nil && m.Path == now["path"],
		})
	}
	state["session_items"], state["busy"] = items, busy
	return state
}

func (o *old) read(in io.Reader) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64<<10), 16<<20)
	for lines.Scan() {
		var r struct {
			ID, Type, Text, Path string
			Images, Files        []string
		}
		line := append([]byte(nil), lines.Bytes()...)
		if err := json.Unmarshal(line, &r); err != nil {
			o.write(map[string]any{"type": "notice", "text": "Invalid JSON request"})
			continue
		}
		answer := map[string]any{"type": "response", "id": r.ID, "ok": true}
		if err := o.do(r.Type, r.Text, r.Path, r.Images, r.Files, line, answer); err != nil {
			answer["ok"], answer["error"] = false, err.Error()
		}
		o.write(answer)
	}
	return lines.Err()
}

func (o *old) do(kind, text, path string, images, files []string, line []byte, answer map[string]any) error {
	o.mu.Lock()
	id := o.session
	o.mu.Unlock()
	switch kind {
	case "cancel":
		return o.agent.Cancel(id)
	case "step":
		blocks := []acp.Block{}
		if text != "" {
			blocks = append(blocks, acp.Text(text))
		}
		for _, p := range images {
			blocks = append(blocks, acp.Block{Type: "image", URI: acp.FileURI(p)})
		}
		for _, p := range files {
			blocks = append(blocks, acp.Block{Type: "resource_link", URI: acp.FileURI(p), Name: p})
		}
		one := o.srv.get(id)
		if one == nil {
			return errors.New("the session has ended")
		}
		if _, _, err := one.input(blocks); err != nil {
			return err
		}
		if one.working() {
			return errors.New("Axon is already working")
		}
		go func() { // how it ends comes as _axon/state
			_ = o.agent.Call(context.Background(), acp.MethodPrompt, acp.Prompt{SessionID: id, Prompt: blocks}, nil)
		}()
		return nil
	case "switch_session":
		if one := o.srv.get(id); one != nil && one.working() {
			return errBusy
		}
		if _, err := o.open(path); err != nil {
			return err
		}
		if o.session != id {
			_ = o.agent.Call(context.Background(), acp.MethodClose, map[string]any{"sessionId": id}, nil)
		}
		answer["state"] = o.full(o.state, false)
		return nil
	}
	var params map[string]any
	_ = json.Unmarshal(line, &params)
	delete(params, "id")
	delete(params, "type")
	params["sessionId"] = id
	var back struct {
		Data  json.RawMessage `json:"data"`
		State map[string]any  `json:"state"`
	}
	if err := o.agent.Call(context.Background(), "_axon/"+kind, params, &back); err != nil {
		return err
	}
	if len(back.Data) > 0 && string(back.Data) != "null" {
		answer["data"] = back.Data
	}
	answer["state"] = o.full(back.State, false)
	return nil
}

func (o *old) event(ev map[string]any) { o.write(map[string]any{"type": "event", "event": ev}) }

func (o *old) update(_ string, u acp.Update) {
	switch u.Kind {
	case acp.UpdateAgent:
		o.event(map[string]any{"kind": "token", "text": u.Text()})
	case acp.UpdateThought:
		o.event(map[string]any{"kind": "reasoning", "text": u.Text()})
	case acp.UpdateTool:
		o.args[u.ToolCallID] = u.RawInput
	case acp.UpdateToolNews:
		o.args[u.ToolCallID] = u.RawOutput
	}
}

func (o *old) extra(method string, params json.RawMessage) {
	var m struct {
		Event       map[string]any `json:"event"`
		State       map[string]any `json:"state"`
		Busy        *bool          `json:"busy"`
		Interrupted bool           `json:"interrupted"`
		Error       string         `json:"error"`
	}
	if json.Unmarshal(params, &m) != nil {
		return
	}
	if tool, ok := m.Event["tool"].(map[string]any); ok {
		id, _ := tool["ID"].(string)
		switch m.Event["kind"] {
		case "tool_call":
			tool["Args"] = o.args[id]
		case "tool_result":
			tool["Result"] = o.args[id]
			delete(o.args, id)
		}
	}
	switch {
	case m.Event != nil:
		o.event(m.Event)
	case m.Busy != nil && !*m.Busy:
		done := map[string]any{"type": "turn_complete", "ok": m.Error == "" && !m.Interrupted, "interrupted": m.Interrupted, "state": o.full(m.State, false)}
		if m.Error != "" {
			done["error"] = m.Error
		}
		o.write(done)
	}
}
