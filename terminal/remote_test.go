package terminal

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/coder/serve"
	"github.com/atakang7/axon/v2/terminal/ui"
)

// The daemon is replaced while the agent works: the window finds the agent
// again, and the job the user asked for ends once.
func TestTheWindowFindsItsAgentAgain(t *testing.T) {
	e := hosttest.New(t)
	asked, answer := make(chan struct{}, 9), make(chan struct{})
	e.LLM.Script(func(_ int, body map[string]any) []string {
		if strings.Contains(fmt.Sprint(body["messages"]), "You name coding sessions") {
			return []string{hosttest.TextChunk("a title"), hosttest.UsageChunk(5, 5)}
		}
		asked <- struct{}{}
		<-answer
		return []string{hosttest.TextChunk("finished"), hosttest.UsageChunk(5, 5)}
	})
	l, err := host.Prepare(host.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	srv := serve.New(ctx, l)
	defer srv.Close()
	var line net.Conn
	r := &remote{ctx: ctx, bridge: &ui.Bridge{}, cwd: e.Work, dial: func(context.Context) (io.ReadWriteCloser, error) {
		here, there := net.Pipe()
		line = here
		go func() { _ = srv.Serve(there) }()
		return here, nil
	}}
	if err := openRemote(r, "", ""); err != nil {
		t.Fatal(err)
	}
	defer r.hangup()
	did := make(chan error, 1)
	go func() { did <- r.Step(ctx, "the long job") }()
	<-asked
	line.Close()
	time.AfterFunc(200*time.Millisecond, func() { close(answer) })
	select {
	case err := <-did:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the step never ended")
	}
	if s := r.Session(); s.Turn != 1 || len(asked) != 0 {
		t.Errorf("turn %d, asked %d more times", s.Turn, len(asked))
	}
	if err := r.SetModel("fake", "no such model"); err != nil && strings.Contains(err.Error(), "gone") {
		t.Error(err)
	}
}
