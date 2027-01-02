package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/view"
	"github.com/atakang7/axon/v2/terminal/ui"
)

// fakeAgent speaks as an Axon agent does, and remembers what it was asked.
type fakeAgent struct {
	mu      sync.Mutex
	asked   []string // method and parameters
	turn    int
	working bool
	work    chan struct{} // when set, a prompt waits for it
	lines   []net.Conn
	conns   []*acp.Conn
}

func (a *fakeAgent) dial(context.Context) (io.ReadWriteCloser, error) {
	here, there := net.Pipe()
	var conn *acp.Conn
	conn = acp.NewConn(there, there, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		return a.answer(conn, method, params)
	})
	a.mu.Lock()
	a.lines, a.conns = append(a.lines, here), append(a.conns, conn)
	a.mu.Unlock()
	go func() { _ = conn.Serve(context.Background()) }()
	return here, nil
}

func (a *fakeAgent) state() map[string]any {
	return map[string]any{"name": "shop", "provider": "fake", "model": "m1", "context_limit": 1000,
		"providers": map[string][]string{"fake": {"m1", "m2"}},
		"session":   map[string]any{"id": "s1", "path": "/s/s1.json", "cwd": "/work", "turn": a.turn, "messages": 3}}
}

func (a *fakeAgent) answer(c *acp.Conn, method string, params json.RawMessage) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, method+" "+string(params))
	switch method {
	case acp.MethodInitialize:
		return map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}}, nil
	case acp.MethodNew, acp.MethodResume:
		return map[string]any{"sessionId": "s1", "_meta": map[string]any{"axon": map[string]any{"busy": a.working, "state": a.state()}}}, nil
	case acp.MethodPrompt:
		a.working = true
		return acp.Later(func() (any, error) {
			if a.work != nil {
				<-a.work
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			a.turn++
			a.working = false
			now := a.conns[len(a.conns)-1]
			_ = now.Notify(acp.MethodUpdate, map[string]any{"sessionId": "s1", "update": acp.Said(acp.UpdateAgent, "the answer")})
			_ = now.Notify(view.MethodState, map[string]any{"sessionId": "s1", "state": a.state()})
			return acp.Done{StopReason: acp.StopEndTurn}, nil
		}), nil
	}
	return map[string]any{"data": nil, "state": a.state()}, nil
}

func (a *fakeAgent) was(asked string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return strings.Contains(strings.Join(a.asked, "\n"), asked)
}

func launcher(a *fakeAgent) Launcher {
	return Launcher{
		Open:     func(ctx context.Context, _ home.LineAsk) (io.ReadWriteCloser, error) { return a.dial(ctx) },
		Offer:    func(context.Context) string { return "" },
		Replaced: func(func() bool) {},
	}
}

func screen(t *testing.T, show func(context.Context, *ui.Bridge, ui.Options) error) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := runUI
	runUI = show
	t.Cleanup(func() { runUI = old })
}

// The daemon is replaced while the agent works: the window finds the agent
// again, and the job the user asked for ends once.
func TestTheWindowFindsItsAgentAgain(t *testing.T) {
	a := &fakeAgent{work: make(chan struct{})}
	r := &remote{ctx: context.Background(), emit: func(context.Context, view.Event) {}, cwd: "/work", dial: a.dial}
	if err := openRemote(r, "", false); err != nil {
		t.Fatal(err)
	}
	defer r.hangup()
	did := make(chan error, 1)
	go func() { did <- r.Step(r.ctx, "the long job") }()
	for end := time.Now().Add(5 * time.Second); !a.was(acp.MethodPrompt); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the job never started")
		}
	}
	a.lines[0].Close()
	time.AfterFunc(100*time.Millisecond, func() { close(a.work) })
	select {
	case err := <-did:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the step never ended")
	}
	if turn := r.State().Session.Turn; turn != 1 {
		t.Errorf("turn %d, want the job done once", turn)
	}
}

func TestTheWindowShowsAndSteersItsAgent(t *testing.T) {
	a := &fakeAgent{}
	screen(t, func(ctx context.Context, _ *ui.Bridge, o ui.Options) error {
		if s := o.Agent.State(); s.Name != "shop" || s.Model != "m1" || s.Session.Messages != 3 {
			t.Errorf("shows %+v", s)
		}
		high := "high"
		for what, err := range map[string]error{
			"step":     o.Agent.Step(ctx, "hello"),
			"model":    o.Agent.SetModel("fake", "m2"),
			"pruner":   o.Agent.SetPrunerModel("fake", "m1"),
			"explorer": o.Agent.SetExplorerModel("fake", "m1"),
			"route":    o.Agent.SetRoute("fast"),
			"thinking": o.Agent.SetModelOpts(view.ModelOpts{ReasoningEffort: &high}),
			"favorite": o.Agent.SetFavorite("m2", true),
			"theme":    o.SaveTheme("matcha"),
		} {
			if err != nil {
				t.Errorf("%s: %v", what, err)
			}
		}
		if list, _ := o.Agent.Models("M2", false); len(list) != 1 || list[0].ID != "m2" {
			t.Errorf("models = %+v", list)
		}
		return errors.New("tty")
	})
	if err := Run(nil, launcher(a)); err == nil || err.Error() != "tty" {
		t.Errorf("the screen's error must surface, got %v", err)
	}
	for _, want := range []string{`"model":"m2"`, "_axon/select_pruner", "_axon/select_explorer", `"route":"fast"`, `"reasoning_effort":"high"`, "_axon/favorite"} {
		if !a.was(want) {
			t.Errorf("the agent was never asked %s", want)
		}
	}
	if theme("old") != "matcha" {
		t.Errorf("theme = %q", theme("old"))
	}
}

func TestNoAgentNoScreen(t *testing.T) {
	screen(t, func(context.Context, *ui.Bridge, ui.Options) error { t.Error("the screen opened"); return nil })
	with := launcher(nil)
	with.Open = func(context.Context, home.LineAsk) (io.ReadWriteCloser, error) { return nil, errors.New("no agent") }
	if err := Run(nil, with); err == nil {
		t.Error("an agent that does not start must be said")
	}
}

func TestAReplacedWindowComesBackInItsSession(t *testing.T) {
	a := &fakeAgent{}
	screen(t, func(context.Context, *ui.Bridge, ui.Options) error { return nil })
	t.Setenv(resumeEnv, "s1")
	if err := Run(nil, launcher(a)); err != nil {
		t.Fatal(err)
	}
	if !a.was(acp.MethodResume+` {"`) || a.was(acp.MethodNew) {
		t.Errorf("asked %q", a.asked)
	}
}

// One prompt without a screen starts a session of its own and prints only the
// answer to stdout.
func TestOnce(t *testing.T) {
	a := &fakeAgent{}
	out, err := os.CreateTemp(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	old := os.Stdout
	os.Stdout = out
	line, _ := a.dial(context.Background())
	err = Once(context.Background(), line, "/work", "hi")
	os.Stdout = old
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out.Name()); string(got) != "the answer\n" {
		t.Errorf("stdout = %q", got)
	}
	if !a.was(`"fresh":true`) {
		t.Errorf("asked %q", a.asked)
	}
}

func TestAnInterruptedRunIsNotAnError(t *testing.T) {
	a := &fakeAgent{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	line, _ := a.dial(ctx)
	if err := Once(ctx, line, "/work", "hi"); err != nil || a.was(acp.MethodPrompt) {
		t.Errorf("an interrupted run is not an error: %v", err)
	}
}
