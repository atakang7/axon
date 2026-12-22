package phone

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
)

func TestStopWorksWhileAxonIsStillThinking(t *testing.T) {
	fast(t)
	g := newTelegram(t)
	asked := make(chan string, 9)
	p := &Phone{
		Feedback: &fakeFeedback{news: make(chan feedback.News)}, Base: g.URL, File: filepath.Join(t.TempDir(), "phone.json"),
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
	if err := store(p.File, Pairing{Token: "T", Chat: 7}); err != nil {
		t.Fatal(err)
	}
	start(t, p)
	say := func(id int, text string) {
		g.ups <- fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"chat":{"id":7},"text":%q}}`, id, id, text)
	}
	say(1, "write a long story")
	if got := <-asked; got != "write a long story" {
		t.Fatal(got)
	}
	g.want(t, "sendChatAction")
	say(2, "and a poem")
	say(3, "Stop!")
	g.want(t, "sendMessage", "Stopped.")
	say(4, "quick")
	if got := <-asked; got != "quick" {
		t.Fatalf("after the stop it went on with %q", got)
	}
	for {
		if c := g.want(t); c[:4] == "send" && c[:11] == "sendMessage" {
			break
		}
	}
	g.quiet(t)
}

func TestWhatCountsAsStop(t *testing.T) {
	for s, want := range map[string]bool{"stop": true, "STOP.": true, "İptal": true, "IPTAL": true, "Bırak": true, "Boşver": true, "stop the music": false, "": false, "don't stop": false} {
		if isStop(s) != want {
			t.Errorf("isStop(%q) = %v", s, !want)
		}
	}
}
