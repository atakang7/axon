package phone

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/stream"
)

// A voice note can come with words: "answer them", and what a customer said.
func TestWhatCameWithAVoiceNoteIsNotLost(t *testing.T) {
	fast(t)
	g, known := newPlace(), stream.New()
	if err := known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	about := make(chan string, 1)
	start(t, &Phone{Feedback: &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)},
		Kinds: g.kinds(), Known: known, Away: func() bool { return true },
		Hear: func(_ context.Context, ogg []byte) (string, error) {
			if strings.HasSuffix(string(ogg), "bad") {
				return "", errors.New("away")
			}
			return "heard " + string(ogg), nil
		},
		Keep: func(_ []byte, a string, _ error) string { about <- a; return "Later." },
		Ask:  func(_ context.Context, s string) (string, error) { return "You said " + s, nil }})

	g.ups <- Event{Mark: 1, ID: "a", Text: "answer them", Voice: "v"}
	g.want(t, "Fetch v")
	g.want(t, "Typing")
	g.want(t, "Say You said answer them", "The voice note says: heard bytes of v")

	g.ups <- Event{Mark: 2, ID: "b", Text: "and them", Voice: "bad"}
	if a := <-about; !strings.Contains(a, "and them") {
		t.Errorf("kept without its words: %q", a)
	}
}
