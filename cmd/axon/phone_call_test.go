package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/node"
	"github.com/atakang7/axon/v2/internal/stream"
)

func TestAClosedPhoneIsCalled(t *testing.T) {
	grace, turn := callGrace, callTurn
	callGrace, callTurn = 300*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { callGrace, callTurn = grace, turn })
	calls := make(chan int, 9)
	var gone atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if gone.Load() {
			w.WriteHeader(http.StatusGone)
			return
		}
		calls <- len(b)
	}))
	defer srv.Close()
	page := newPhonePage(func(context.Context) (node.Own, error) { return node.Own{}, nil }, nil, "pc", filepath.Join(t.TempDir(), "push.json"), stream.New())
	page.phones.Client = srv.Client()
	ask := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		page.ServeHTTP(w, httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body)))
		return w
	}

	router := feedback.New(noWork{})
	var places atomic.Int32
	news := remoteNews{feedback.Local{Router: router}, &places}
	var elsewhere atomic.Bool
	caller := &phoneCaller{phones: page.phones, added: page.added, news: news, away: func() bool { return router.Listeners() <= int(places.Load()) },
		mine: func(home string) bool { return home == "pc" && !elsewhere.Load() }}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); caller.Run(ctx) }()
	t.Cleanup(func() { stop(); <-ended }) // before the times are put back
	time.Sleep(20 * time.Millisecond)
	if places.Load() != 0 {
		t.Error("listens without a phone to call")
	}

	for path, kind := range map[string]string{"/phone/sw.js": "text/javascript", "/phone/icon.png": "image/png", "/phone/app.webmanifest": "application/manifest+json"} {
		if w := ask("GET", path, ""); w.Code != 200 || w.Header().Get("Content-Type") != kind || w.Body.Len() == 0 {
			t.Errorf("%s: %d %s", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
	if w := ask("GET", "/phone/push.json", ""); w.Code != 404 {
		t.Errorf("gave away %d", w.Code)
	}
	if w := ask("GET", "/phone/key", ""); len(w.Body.String()) != 87 {
		t.Errorf("key %q", w.Body)
	}
	if w := ask("POST", "/phone/call", `{"endpoint":"x"}`); w.Code != 400 {
		t.Errorf("took a phone it can't call: %d", w.Code)
	}
	if w := ask("POST", "/phone/call", `{"endpoint":"`+srv.URL+`/a","keys":{"p256dh":"BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4","auth":"BTBZMqHH6r4Tts7J_aSIgg"}}`); w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for end := time.Now().Add(5 * time.Second); places.Load() == 0 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}

	router.Remind("The login works.", time.Now(), nil, nil)
	select {
	case <-calls:
	case <-time.After(5 * time.Second):
		t.Fatal("the phone was not called")
	}

	// While it is another machine's turn, this one leaves the news to it.
	elsewhere.Store(true)
	for end := time.Now().Add(5 * time.Second); caller.serving.Load() && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	if n := router.Remind("Tea.", time.Now(), nil, nil); !router.Claim(n.ID) || caller.serving.Load() {
		t.Error("took news out of turn")
	}
	elsewhere.Store(false)
	for end := time.Now().Add(5 * time.Second); places.Load() == 0 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}

	// Somebody at the computer hears it there, and the phone stays quiet.
	there, quit := context.WithCancel(t.Context())
	go feedback.Local{Router: router}.Listen(there, func(n feedback.News) { router.Claim(n.ID) })
	for end := time.Now().Add(5 * time.Second); router.Listeners() < 2 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	router.Remind("The page is blue.", time.Now(), nil, nil)
	select {
	case <-calls:
		t.Error("told twice")
	case <-time.After(callGrace * 2):
	}

	// The phone took no more calls: what it missed is told where they are.
	quit()
	for end := time.Now().Add(5 * time.Second); router.Listeners() > 1 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	gone.Store(true)
	router.Remind("The shop is open.", time.Now(), nil, nil)
	for end := time.Now().Add(5 * time.Second); places.Load() > 0 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	heard := make(chan string, 9)
	go feedback.Local{Router: router}.Listen(t.Context(), func(n feedback.News) {
		if router.Claim(n.ID) {
			heard <- n.Line
		}
	})
	select {
	case line := <-heard:
		if line != "The shop is open." {
			t.Errorf("heard %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Error("the news is lost with the phone")
	}
}
