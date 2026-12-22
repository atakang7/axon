package phone

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/atakang7/axon/v2/internal/feedback"
)

func TestASpokenStopCountsAtOnce(t *testing.T) {
	fast(t)
	g, f := newTelegram(t), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	file := filepath.Join(t.TempDir(), "phone.json")
	if err := store(file, Pairing{Token: "T", Chat: 7}); err != nil {
		t.Fatal(err)
	}
	var heard atomic.Int32
	asked, says := make(chan string, 9), make(chan string, 9)
	go func() { says <- "and the footer"; says <- "Stop."; says <- "hello" }()
	start(t, &Phone{Feedback: f, Base: g.URL, File: file, Away: func() bool { return true },
		Hear: func(context.Context, []byte) (string, error) { heard.Add(1); return <-says, nil },
		Ask: func(ctx context.Context, s string) (string, error) {
			if asked <- s; s == "a long job" {
				<-ctx.Done() // until the user stops it
				return "", ctx.Err()
			}
			return "You said " + s, nil
		}})

	g.ups <- `{"update_id":1,"message":{"message_id":5,"chat":{"id":7},"text":"a long job"}}`
	<-asked
	g.want(t, "sendChatAction")
	g.ups <- `{"update_id":2,"message":{"message_id":6,"chat":{"id":7},"voice":{"file_id":"v2"}}}`
	g.want(t, "getFile", "v2")
	g.ups <- `{"update_id":3,"message":{"message_id":7,"chat":{"id":7},"voice":{"file_id":"v3"}}}`
	g.want(t, "getFile", "v3")
	g.want(t, "sendMessage", "Stopped.")

	g.ups <- `{"update_id":4,"message":{"message_id":8,"chat":{"id":7},"voice":{"file_id":"v4"}}}`
	g.want(t, "getFile", "v4")
	if s := <-asked; s != "hello" {
		t.Errorf("after the stop it is asked %q", s)
	}
	if n := heard.Load(); n != 3 {
		t.Errorf("3 notes were listened to %d times", n)
	}
}
