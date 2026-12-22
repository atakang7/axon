package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Without a network there is still a voice, and it says what is wrong.
func TestTheVoiceSaysWhatIsWrong(t *testing.T) {
	was := errHold
	errHold = 10 * time.Millisecond
	defer func() { errHold = was }()
	w, c := newWorld(t)
	said, cut := make(chan string, 9), make(chan bool, 9)
	hold := make(chan struct{})
	c.p.keep = func([]heldWord) error { return nil }
	c.p.plain = func(ctx context.Context, text string) {
		said <- text
		select {
		case <-hold:
			cut <- false
		case <-ctx.Done():
			cut <- true
		}
	}
	hears := func(want string) {
		t.Helper()
		select {
		case got := <-said:
			if !strings.Contains(got, want) {
				t.Fatalf("said %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("silence, want %q", want)
		}
	}

	w.sttFail.Store(true)
	talk(c)
	hears("holding on to that")
	time.Sleep(60 * time.Millisecond)
	if c.get() != vError {
		t.Fatal("it went on while it was still explaining")
	}
	// The user need not hear it out.
	w.sttFail.Store(false)
	talk(c)
	if !<-cut {
		t.Error("it talked over the user")
	}
	waitFor(t, c, vIdle)

	// News that the real voice cannot say is said all the same.
	w.ttsFail.Store(true)
	c.post(vevent{kind: evSpeak, text: "[softly] The shop is ready."})
	hears("The shop is ready.")
	close(hold)
	<-cut
	waitFor(t, c, vIdle)

	// Done, but the answer could not be spoken: it is not done a second time.
	turns := 0
	c.p.streamTurn = func(context.Context, string, func(voicePlayer)) ([]byte, error) {
		turns++
		return nil, &unspokenError{text: "The light is off.", err: errors.New("offline")}
	}
	talk(c)
	hears("The light is off.")
	<-cut
	waitFor(t, c, vIdle)
	w.ttsFail.Store(false)
	before := w.ttsCalls.Load()
	c.post(vevent{kind: evRetry})
	eventually(t, func() bool { return w.ttsCalls.Load() == before+1 })
	waitFor(t, c, vIdle)
	if turns != 1 {
		t.Errorf("it was done %d times", turns)
	}

	c.p.streamTurn = func(context.Context, string, func(voicePlayer)) ([]byte, error) {
		return nil, &httpStatusErr{code: http.StatusPaymentRequired}
	}
	talk(c)
	hears("credit has run out")
}
