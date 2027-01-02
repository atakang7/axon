package voice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/view"
)

// pretend is an agent that knows nothing of Axon but ACP. It repeats what it
// hears, and hangs up on "die" the first time.
func pretend(t *testing.T, asks *[]home.LineAsk) func(context.Context, home.LineAsk) (io.ReadWriteCloser, error) {
	var died atomic.Bool
	return func(_ context.Context, ask home.LineAsk) (io.ReadWriteCloser, error) {
		*asks = append(*asks, ask)
		here, there := net.Pipe()
		var c *acp.Conn
		ctx, cancel := context.WithCancel(t.Context())
		c = acp.NewConn(there, there, func(_ context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case acp.MethodInitialize:
				return struct{}{}, nil
			case acp.MethodNew:
				if slices.ContainsFunc(ask.Args, func(a string) bool { return strings.Contains(a, "shell") }) {
					return nil, errors.New("Voice only reads and sends")
				}
				return acp.Opened{SessionID: "s"}, nil
			case acp.MethodCancel:
				cancel()
				return nil, nil
			case acp.MethodPrompt:
				var p acp.Prompt
				_ = json.Unmarshal(params, &p)
				said := p.Prompt[0].Text
				return acp.Later(func() (any, error) {
					if said == "die" && !died.Swap(true) {
						_ = there.Close()
						return nil, nil
					}
					if said == "wait" {
						<-ctx.Done()
						return acp.Done{StopReason: acp.StopCancelled}, nil
					}
					for _, w := range strings.SplitAfter(said, " ") {
						_ = c.Notify(acp.MethodUpdate, map[string]any{"sessionId": "s", "update": acp.Said(acp.UpdateAgent, w)})
					}
					_ = c.Notify(view.MethodSay, map[string]string{"text": "by the way"})
					return acp.Done{StopReason: acp.StopEndTurn}, nil
				}), nil
			}
			return nil, acp.NoMethod(method)
		})
		go func() { _ = c.Serve(t.Context()) }()
		return here, nil
	}
}

func TestAnyAgentCanBeBehindVoice(t *testing.T) {
	var asks []home.LineAsk
	said := make(chan string, 4)
	a := &agent{dial: pretend(t, &asks), say: func(s string) { said <- s }}
	ask := func(ctx context.Context, words string) (string, error) {
		var heard strings.Builder
		err := a.ask(ctx, words, func(w string) { heard.WriteString(w) }, func(string) {})
		return heard.String(), err
	}
	if got, err := ask(t.Context(), "hello there"); err != nil || got != "hello there" {
		t.Fatalf("%q, %v", got, err)
	}
	if got := <-said; got != "by the way" {
		t.Errorf("said %q", got)
	}
	// The line breaks before a word came: it is asked once more on a new one.
	if got, err := ask(t.Context(), "die"); err != nil || got != "die" || len(asks) != 2 {
		t.Errorf("%q, %v, %d lines", got, err, len(asks))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := ask(ctx, "wait"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("stopped with %v", err)
	}
	if got, err := ask(t.Context(), "and now"); err != nil || got != "and now" {
		t.Errorf("after a stop: %q, %v", got, err)
	}

	// Another pick answers from the next sentence, and one that says no is not taken.
	t.Cleanup(func() { _ = saveVoicePrefs(voicePrefs{}) })
	if err := pickAgent("pirate.yaml", a.dial); err != nil {
		t.Fatal(err)
	}
	if _, err := ask(t.Context(), "arr"); err != nil {
		t.Fatal(err)
	}
	if last := asks[len(asks)-1]; last.Agent != "voice" || len(last.Args) != 2 || !strings.HasSuffix(last.Args[1], "pirate.yaml") {
		t.Errorf("asked for %+v", last)
	}
	if err := pickAgent("shell.yaml", a.dial); err == nil || !strings.HasSuffix(loadVoicePrefs().Agent, "pirate.yaml") {
		t.Errorf("%v, %+v", err, loadVoicePrefs())
	}
}
