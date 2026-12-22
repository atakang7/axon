package control

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAMachineThatWentDarkDoesNotHoldTheListener(t *testing.T) {
	was := streamStarts
	streamStarts = 50 * time.Millisecond
	t.Cleanup(func() { streamStarts = was })
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	defer srv.Close()
	defer close(done)
	start := time.Now()
	if _, err := (&HTTPClient{BaseURL: srv.URL}).Subscribe(t.Context()); err == nil || !Unanswered(err) {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatal("it took", d)
	}
}
