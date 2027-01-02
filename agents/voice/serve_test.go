package voice

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/view"
)

// A window hears the answer word by word, and is told of each tool, over ACP.
func TestAWindowTalksToTheAgent(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "k")
	var asked []string
	modelServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/chat/completions" || strings.Contains(string(body), "short friendly greeting") {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		asked = append(asked, string(body))
		if strings.Contains(string(body), `"role":"tool"`) {
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"Quiet "}}]}`+"\n\n"+`data: {"choices":[{"delta":{"content":"it is, from now on."}}]}`+"\n\n")
			return
		}
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"1","function":{"name":"voice_prefs","arguments":"{\"mute\":true}"}}]}}]}`+"\n\n")
	})
	here, there := net.Pipe()
	over := make(chan error, 1)
	go func() { over <- Serve(context.Background(), there) }()

	var words, tools []string
	quiet := make(chan string, 4)
	a, err := acp.Dial(t.Context(), here, acp.Window{
		Update: func(_ string, u acp.Update) {
			if u.Kind == acp.UpdateTool {
				tools = append(tools, u.Title)
			} else {
				words = append(words, u.Text())
			}
		},
		Extra: func(method string, params json.RawMessage) { quiet <- method + string(params) },
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.Open(t.Context(), acp.Open{})
	if err != nil || !strings.Contains(string(s.Meta), `"quiet":false`) {
		t.Fatalf("%+v, %v", s, err)
	}
	_ = a.Notify(view.MethodSpoke, map[string]string{"text": "Coder is done with the shop."})
	done, err := a.Prompt(t.Context(), acp.Prompt{SessionID: s.SessionID, Prompt: []acp.Block{acp.Text("no more news")}})
	if err != nil || done.StopReason != acp.StopEndTurn {
		t.Fatalf("%+v, %v", done, err)
	}
	if got := strings.Join(words, "|"); got != "Quiet |it is, from now on." || strings.Join(tools, " ") != "voice_prefs" {
		t.Errorf("heard %q, tools %v", got, tools)
	}
	if !strings.Contains(asked[0], "Coder is done with the shop.") {
		t.Error("the agent does not know what the window said")
	}
	select {
	case got := <-quiet:
		if got != view.MethodQuiet+`{"quiet":true}` {
			t.Errorf("told %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("nobody told the window to be quiet")
	}
	a.Hangup()
	if err := <-over; err != nil {
		t.Error(err)
	}
}

// BenchmarkFirstWord is what Axon itself adds between a question and the first
// word of the answer: the model answers at once.
func BenchmarkFirstWord(b *testing.B) {
	b.Setenv("OPENROUTER_API_KEY", "k")
	modelServer(b, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"All of it is done."}}]}`+"\n\n")
	})
	DisableCallLimits()
	first := make(chan struct{}, 1)
	b.Run("inside", func(b *testing.B) {
		m, err := newMind("k", func(string) {}, func(bool) {})
		if err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			if _, err := m.brain.HandleStream(b.Context(), "hi", func(string) {}, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("over ACP", func(b *testing.B) {
		here, there := net.Pipe()
		go func() { _ = Serve(context.Background(), there) }()
		a, err := acp.Dial(b.Context(), here, acp.Window{Update: func(string, acp.Update) {
			select {
			case first <- struct{}{}:
			default:
			}
		}})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := a.Open(b.Context(), acp.Open{}); err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			if _, err := a.Prompt(b.Context(), acp.Prompt{SessionID: session, Prompt: []acp.Block{acp.Text("hi")}}); err != nil {
				b.Fatal(err)
			}
			<-first
		}
		a.Hangup()
	})
}
