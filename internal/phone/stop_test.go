package phone

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/stream"
)

func TestStopWorksWhileAxonIsStillThinking(t *testing.T) {
	fast(t)
	g := newPlace()
	asked := make(chan string, 9)
	p := &Phone{
		Feedback: &fakeFeedback{news: make(chan feedback.News)}, Kinds: g.kinds(), Known: stream.New(),
		Away: func() bool { return true },
		Ask: func(ctx context.Context, s string) (string, error) {
			asked <- s
			if s == "quick" {
				return "done", nil
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(5 * time.Second):
				return "too late", nil
			}
		},
	}
	if err := p.Known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	start(t, p)
	say := func(id int, text string) {
		g.ups <- Event{Mark: int64(id), ID: fmt.Sprint(id), Text: text}
	}
	say(1, "write a long story")
	if got := <-asked; got != "write a long story" {
		t.Fatal(got)
	}
	g.want(t, "Typing")
	say(2, "and a poem")
	say(3, "Stop!")
	g.want(t, "Say Stopped.")
	say(4, "quick")
	if got := <-asked; got != "quick" {
		t.Fatalf("after the stop it went on with %q", got)
	}
	for {
		if c := g.want(t); c[:4] == "Say " {
			break
		}
	}
	g.quiet(t)
}

func TestWhatCountsAsStop(t *testing.T) {
	for s, want := range map[string]bool{"stop": true, "STOP.": true, "İptal": true, "IPTAL": true, "Bırak": true, "Boşver": true, "stop the music": false, "": false, "don't stop": false} {
		if IsStop(s) != want {
			t.Errorf("IsStop(%q) = %v", s, !want)
		}
	}
}
