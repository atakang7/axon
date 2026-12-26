package feedback

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

// A wish sent from a phone that is then locked is done once, and its answer
// arrives: on the page if that comes back, and otherwise wherever the user is.
func TestAPageThatLosesItsLineStillGetsItsAnswer(t *testing.T) {
	was := comeBack
	comeBack = 300 * time.Millisecond
	asked, let := make(chan string, 9), make(chan error, 9)
	told := make(chan bool, 9)
	known := stream.New()
	start := func() *Router {
		r := New(&fakeWork{})
		r.known = known
		r.Ask = func(_ context.Context, text string) (string, error) { asked <- text; return "Done.", <-let }
		r.Got = func(answer string, reached bool) { told <- reached }
		return r
	}
	r := start()
	post := func(ctx context.Context, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/v1/feedback/ask", strings.NewReader(body)).WithContext(ctx))
		return w
	}
	cut := func(body string) {
		ctx, off := context.WithCancel(t.Context())
		gone := make(chan struct{})
		go func() { defer close(gone); post(ctx, body) }()
		<-asked
		off()
		<-gone
	}
	reached := func(want bool) {
		t.Helper()
		select {
		case got := <-told:
			if got != want {
				t.Fatalf("reached the user: %v, want %v", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the answer went nowhere")
		}
	}

	const blue = `{"text":"make it blue","key":"k1"}`
	cut(blue)
	let <- nil
	if w := post(t.Context(), blue); w.Code != 200 || !strings.Contains(w.Body.String(), "Done.") {
		t.Fatalf("back again: %d %s", w.Code, w.Body)
	}
	if w := post(t.Context(), `{"key":"k1","got":true}`); w.Code != http.StatusNoContent {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	reached(true)

	cut(`{"text":"and the shop","key":"k2"}`)
	let <- nil
	reached(false)

	cut(`{"text":"and the cart","key":"k3"}`)
	let <- errors.New("no credit left")
	n := make(chan News, 1)
	ctx, off := context.WithTimeout(t.Context(), 5*time.Second)
	defer off()
	_ = r.Listen(ctx, 0, func(got News) error { n <- got; return errors.New("enough") })
	if got := <-n; got.Line != "no credit left" {
		t.Errorf("told %q", got.Line)
	}

	r = start() // Axon was started again
	if w := post(t.Context(), blue); !strings.Contains(w.Body.String(), "comes by itself") {
		t.Errorf("after a restart: %d %s", w.Code, w.Body)
	}
	if len(asked) != 0 || len(told) != 0 {
		t.Errorf("done %d times more, told %d times more", len(asked), len(told))
	}
	comeBack = was
}
