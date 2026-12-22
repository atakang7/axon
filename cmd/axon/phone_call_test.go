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
)

func TestAClosedPhoneIsCalled(t *testing.T) {
	was := callGrace
	callGrace = 300 * time.Millisecond
	t.Cleanup(func() { callGrace = was })
	calls := make(chan int, 9)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls <- len(b)
	}))
	defer srv.Close()
	page := newPhonePage(func(context.Context) (node.Own, error) { return node.Own{}, nil }, nil, filepath.Join(t.TempDir(), "push.json"))
	page.phones.Client = srv.Client()
	ask := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		page.ServeHTTP(w, httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body)))
		return w
	}

	router := feedback.New(noWork{})
	var places atomic.Int32
	news := remoteNews{feedback.Local{Router: router}, &places}
	go callPhones(t.Context(), page.phones, page.added, news, func() bool { return router.Listeners() <= int(places.Load()) })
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

	router.Remind("The login works.", time.Now(), nil)
	select {
	case <-calls:
	case <-time.After(5 * time.Second):
		t.Fatal("the phone was not called")
	}

	// Somebody at the computer hears it there, and the phone stays quiet.
	go feedback.Local{Router: router}.Listen(t.Context(), func(n feedback.News) { router.Claim(n.ID) })
	for end := time.Now().Add(5 * time.Second); router.Listeners() < 2 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	router.Remind("The page is blue.", time.Now(), nil)
	select {
	case <-calls:
		t.Error("told twice")
	case <-time.After(callGrace * 2):
	}
}
