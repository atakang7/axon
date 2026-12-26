package phone

import (
	"context"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/stream"
)

func TestAnAnswerKnowsWhatItPointsAt(t *testing.T) {
	fast(t)
	g, known := newPlace(), stream.New()
	if err := known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	f, asked := &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}, make(chan string, 9)
	p := &Phone{Feedback: f, Kinds: g.kinds(), Known: known, Pictures: t.TempDir(), Away: func() bool { return true },
		Hear: func(_ context.Context, ogg []byte) (string, error) { return "heard " + string(ogg), nil },
		Ask:  func(_ context.Context, s string) (string, error) { asked <- s; return "", nil }}
	p.remember("m1", result{Card: "card-1", Machine: "lab"})
	start(t, p)

	g.ups <- Event{Mark: 1, ID: "a", Text: "darker", ReplyTo: "m1", Quote: "the footer"}
	if w := <-f.said; w.CardID != "card-1" || w.Text != "darker" || w.About != "the footer" {
		t.Errorf("about a result: %+v", w)
	}
	g.ups <- Event{Mark: 2, ID: "b", Text: "like this", ReplyTo: "old", Quote: "the roof", WasVoice: "v", WasFiles: []File{{Ref: "pic", Name: "shop.png"}}}
	if s := <-asked; !strings.Contains(s, "heard bytes of v") || !strings.Contains(s, "shop.png") || !strings.Contains(s, "the roof") {
		t.Errorf("about something older: %q", s)
	}
}
