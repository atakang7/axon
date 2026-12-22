package phone

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Telegram's "typing" goes away after five seconds. A long answer must not
// look like no answer, and why there is none is told in Axon's own words.
func TestTypingLastsAsLongAsThinking(t *testing.T) {
	fast(t)
	every := typingEvery
	typingEvery = 20 * time.Millisecond
	t.Cleanup(func() { typingEvery = every })
	g, f := newTelegram(t), &fakeFeedback{}
	enough := make(chan struct{})
	p := &Phone{Feedback: f, Base: g.URL, File: filepath.Join(t.TempDir(), "phone.json"), Away: func() bool { return true },
		Ask: func(context.Context, string) (string, error) {
			<-enough
			return "", errors.New("I can't reach my model.")
		}}
	if err := store(p.File, Pairing{Token: "T", Chat: 7}); err != nil {
		t.Fatal(err)
	}
	start(t, p)
	g.ups <- `{"update_id":1,"message":{"message_id":5,"chat":{"id":7},"text":"think hard"}}`
	for range 3 {
		g.want(t, "sendChatAction")
	}
	close(enough)
	for c := ""; c == ""; {
		select {
		case c = <-g.calls:
			if len(c) > 14 && c[:14] == "sendChatAction" {
				c = ""
			} else if want := `"text":"I can't reach my model."`; !strings.Contains(c, want) {
				t.Fatalf("%s lacks %s", c, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no answer")
		}
	}
	g.quiet(t)
}
