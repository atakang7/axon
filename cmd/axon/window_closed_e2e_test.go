package main

import (
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"
)

// What the user said to a busy window is told back to them when the window
// closes before getting to it: they were told that it had arrived.
func TestAWindowThatClosesLosesNoSpokenRequest(t *testing.T) {
	e := newCLIEnv(t)
	cfg, settings := bridgeSettings(t, e)
	e.llm.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-t.Context().Done():
		}
	})
	b := startBridge(t, cfg, settings, sideModels{}, nil)
	b.ok(map[string]any{"type": "step", "text": "typed"})
	for _, said := range []string{"run the tests", "make it blue", "and the footer"} {
		if _, err := localSessions().Message(t.Context(), fmt.Sprintf("tui-%d", os.Getpid()), said); err != nil {
			t.Fatalf("%q: %v", said, err)
		}
	}
	time.Sleep(time.Second)
	if err := b.close(); err != nil {
		t.Fatal(err)
	}

	news := startAxonEnv(t, e.work).listen(t, "/v1/feedback/news")
	for _, said := range []string{"run the tests", "make it blue", "and the footer"} {
		news.reads(t, "closed before it got to “"+said+"”")
	}
}
