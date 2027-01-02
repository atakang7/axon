package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/view"
)

// agent is who Voice speaks for: a process of its own, asked over ACP. Any
// agent will do; what it says in a turn is spoken.
type agent struct {
	dial  func(context.Context, home.LineAsk) (io.ReadWriteCloser, error)
	say   func(text string) // it has something to say by itself
	quiet func(bool)

	opening sync.Mutex
	conn    *acp.Agent
	id      string
	pick    string

	asking sync.Mutex // one turn at a time: a cancelled one ends first
	mu     sync.Mutex
	turn   *turn
}

// turn is the one being answered.
type turn struct {
	words func(string)
	tool  func(string)
	heard bool
}

// open is the line to the agent picked, a new one when the last is over.
func (a *agent) open(ctx context.Context, pick string) (*acp.Agent, string, error) {
	a.opening.Lock()
	defer a.opening.Unlock()
	if a.conn != nil {
		select {
		case <-a.conn.Gone():
		default:
			if pick == a.pick {
				return a.conn, a.id, nil
			}
			a.conn.Hangup()
		}
		a.conn = nil
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return nil, "", err
	}
	ask := home.LineAsk{Agent: "voice", Dir: dir, Env: os.Environ()}
	if pick != "" {
		ask.Args = []string{"-agent", pick}
	}
	rw, err := a.dial(ctx, ask)
	if err != nil {
		return nil, "", err
	}
	conn, err := acp.Dial(ctx, rw, acp.Window{
		Info:   acp.Info{Name: "axon-voice"},
		Meta:   json.RawMessage(`{"axon":{}}`),
		Update: func(_ string, u acp.Update) { a.heard(u) },
		Extra:  a.extra,
	})
	if err != nil {
		_ = rw.Close()
		return nil, "", err
	}
	opened, err := conn.Open(ctx, acp.Open{Cwd: dir})
	if err != nil {
		conn.Hangup()
		return nil, "", err
	}
	var meta struct {
		Axon struct {
			Quiet *bool `json:"quiet"`
		} `json:"axon"`
	}
	if json.Unmarshal(opened.Meta, &meta) == nil && meta.Axon.Quiet != nil && a.quiet != nil {
		a.quiet(*meta.Axon.Quiet)
	}
	a.conn, a.id, a.pick = conn, opened.SessionID, pick
	return conn, a.id, nil
}

func (a *agent) heard(u acp.Update) {
	a.mu.Lock()
	t := a.turn
	a.mu.Unlock()
	if t == nil {
		return
	}
	switch u.Kind {
	case acp.UpdateAgent:
		t.heard = true
		t.words(u.Text())
	case acp.UpdateTool:
		t.heard = true
		t.tool(u.Title)
	}
}

func (a *agent) extra(method string, params json.RawMessage) {
	var in struct {
		Text  string `json:"text"`
		Quiet bool   `json:"quiet"`
	}
	if json.Unmarshal(params, &in) != nil {
		return
	}
	switch {
	case method == view.MethodSay && a.say != nil:
		a.say(in.Text)
	case method == view.MethodQuiet && a.quiet != nil:
		a.quiet(in.Quiet)
	}
}

// ask has the agent answer what was said. A line that broke before anything
// came back is tried once more: the daemon may just have been replaced.
func (a *agent) ask(ctx context.Context, said string, words, tool func(string)) error {
	a.asking.Lock()
	defer a.asking.Unlock()
	for try := 0; ; try++ {
		conn, id, err := a.open(ctx, loadVoicePrefs().Agent)
		if err != nil {
			return err
		}
		t := &turn{words: words, tool: tool}
		a.mu.Lock()
		a.turn = t
		a.mu.Unlock()
		done, err := conn.Prompt(ctx, acp.Prompt{SessionID: id, Prompt: []acp.Block{acp.Text(said)}})
		a.mu.Lock()
		if a.turn == t {
			a.turn = nil
		}
		a.mu.Unlock()
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, acp.ErrClosed) && !t.heard && try == 0:
			continue
		case err == nil && done.StopReason == acp.StopCancelled:
			return context.Canceled
		}
		return err
	}
}

// tell passes on something that needs no answer, when the agent is there.
func (a *agent) tell(method string, params any) {
	a.opening.Lock()
	conn := a.conn
	a.opening.Unlock()
	if conn != nil {
		_ = conn.Notify(method, params)
	}
}

// pickAgent puts the agent of an axon.yaml behind Voice, once it says it can
// be; "default" goes back to the built-in one.
func pickAgent(path string, dial func(context.Context, home.LineAsk) (io.ReadWriteCloser, error)) error {
	pick, name := "", "The built-in agent"
	if path != "default" {
		full, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		a := &agent{dial: dial}
		conn, _, err := a.open(context.Background(), full)
		if err != nil {
			return err
		}
		conn.Hangup()
		pick, name = full, full
	}
	p := loadVoicePrefs()
	p.Agent = pick
	if err := saveVoicePrefs(p); err != nil {
		return err
	}
	fmt.Printf("%s is behind Voice from your next sentence on.\n", name)
	return nil
}

// wake opens the line ahead of the first question.
func (j *voiceHub) wake() {
	if _, _, err := j.agent.open(context.Background(), loadVoicePrefs().Agent); err != nil {
		log.Printf("axon voice: no agent yet: %v", err)
	}
}
