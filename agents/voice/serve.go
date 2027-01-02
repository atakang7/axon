package voice

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/view"
)

// session is the id of the one conversation a person has with their voice.
const session = "voice"

// Run is this agent as a program: it serves the window on its input and output.
// With -agent it is the one of that axon.yaml.
func Run(args []string) error {
	fs := flag.NewFlagSet("voice agent", flag.ContinueOnError)
	fs.StringVar(&picked, "agent", "", "an axon.yaml")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return Serve(context.Background(), struct {
		io.Reader
		io.Writer
	}{os.Stdin, os.Stdout})
}

// Serve talks to one window until it leaves and the turn it asked for is over.
func Serve(ctx context.Context, rw io.ReadWriter) error {
	s := &server{}
	s.conn = acp.NewConn(rw, rw, s.handle)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	s.ctx = ctx
	err := s.conn.Serve(ctx)
	if s.mind != nil {
		s.mind.work.Wait()
	}
	return err
}

type server struct {
	conn *acp.Conn
	ctx  context.Context
	mind *mind

	mu     sync.Mutex
	cancel context.CancelFunc // ends the turn that runs
}

func (s *server) handle(_ context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case acp.MethodInitialize:
		return map[string]any{
			"protocolVersion":   1,
			"agentInfo":         acp.Info{Name: "axon-voice", Title: "Axon Voice"},
			"authMethods":       []any{},
			"agentCapabilities": map[string]any{"_meta": map[string]any{"axon": struct{}{}}},
		}, nil
	case acp.MethodNew:
		return s.open()
	case acp.MethodPrompt:
		var p acp.Prompt
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, acp.Invalid(err)
		}
		if s.mind == nil {
			return nil, acp.Invalid(errors.New("unknown session"))
		}
		return s.turn(p), nil
	case acp.MethodCancel, acp.MethodClose:
		s.stop()
		return struct{}{}, nil
	case view.MethodSpoke:
		var said struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(params, &said) == nil && s.mind != nil {
			s.mind.spoke(said.Text)
		}
		return struct{}{}, nil
	case view.MethodWarm:
		go warmHTTP()
		return struct{}{}, nil
	}
	return nil, acp.NoMethod(method)
}

func (s *server) open() (any, error) {
	if picked != "" {
		if _, err := loadVoiceAgent(picked); err != nil {
			return nil, err
		}
	}
	if s.mind == nil {
		key := openRouterKey()
		if key == "" {
			return nil, errNoKey
		}
		m, err := newMind(key, s.say, s.quiet)
		if err != nil {
			return nil, err
		}
		s.mind = m
		go warmHTTP()
		go m.keepBenching(s.ctx)
	}
	meta, _ := json.Marshal(map[string]any{"axon": map[string]any{"quiet": loadManners().NotificationsMuted}})
	return acp.Opened{SessionID: session, Meta: meta}, nil
}

func (s *server) say(text string) {
	_ = s.conn.Notify(view.MethodSay, map[string]string{"text": text})
}

func (s *server) quiet(on bool) {
	_ = s.conn.Notify(view.MethodQuiet, map[string]bool{"quiet": on})
}

func (s *server) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}

// turn answers one thing that was said; a turn that still runs is ended.
func (s *server) turn(p acp.Prompt) acp.Later {
	s.stop()
	ctx, cancel := context.WithCancel(s.ctx)
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	s.mind.work.Add(1)
	return func() (any, error) {
		defer s.mind.work.Done()
		defer cancel()
		var said strings.Builder
		for _, b := range p.Prompt {
			said.WriteString(b.Text)
		}
		tell := func(u acp.Update) {
			_ = s.conn.Notify(acp.MethodUpdate, map[string]any{"sessionId": p.SessionID, "update": u})
		}
		tools := 0
		res, err := s.mind.brain.HandleStream(ctx, said.String(),
			func(words string) { tell(acp.Said(acp.UpdateAgent, words)) },
			func(tool string) {
				if tool != "" {
					tools++
					tell(acp.Update{Kind: acp.UpdateTool, ToolCallID: fmt.Sprint(tools), Title: tool, Status: "in_progress"})
				}
			})
		if ctx.Err() != nil {
			return acp.Done{StopReason: acp.StopCancelled}, nil
		}
		if err != nil {
			return nil, err
		}
		log.Printf("heard %q -> tools=%v spoken_len=%d", clip(said.String()), res.ToolsUsed, len(res.Spoken))
		return acp.Done{StopReason: acp.StopEndTurn}, nil
	}
}
