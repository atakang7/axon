package phone

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

// "Typing" shows for a few seconds only. A long answer must not
// look like no answer, and why there is none is told in Axon's own words.
func TestTypingLastsAsLongAsThinking(t *testing.T) {
	fast(t)
	every := typingEvery
	typingEvery = 20 * time.Millisecond
	t.Cleanup(func() { typingEvery = every })
	g, f := newPlace(), &fakeFeedback{}
	enough := make(chan struct{})
	p := &Phone{Feedback: f, Kinds: g.kinds(), Known: stream.New(), Away: func() bool { return true },
		Ask: func(context.Context, string) (string, error) {
			<-enough
			return "", errors.New("I can't reach my model.")
		}}
	if err := p.Known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	start(t, p)
	g.ups <- Event{Mark: 1, ID: "a", Text: "think hard"}
	for range 3 {
		g.want(t, "Typing")
	}
	close(enough)
	for c := ""; c == ""; {
		select {
		case c = <-g.calls:
			if strings.HasPrefix(c, "Typing") {
				c = ""
			} else if want := "Say I can't reach my model."; !strings.Contains(c, want) {
				t.Fatalf("%s lacks %s", c, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no answer")
		}
	}
	g.quiet(t)
}
