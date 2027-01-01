package feedback

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The client must hear what happened while the connection was down.
func TestClientCatchesUpAfterACut(t *testing.T) {
	was := retryEvery
	retryEvery = 5 * time.Millisecond
	defer func() { retryEvery = was }()
	work, _ := shopAndBlog(t)
	r := New(work)
	srv := httptest.NewServer(r)
	defer srv.Close()
	c := Client{BaseURL: srv.URL}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	heard, done := make(chan News, 8), make(chan struct{})
	go func() { c.Listen(ctx, func(n News) { heard <- n }); close(done) }()
	defer func() { cancel(); <-done }()
	next := func(want string) News {
		t.Helper()
		select {
		case n := <-heard:
			if !strings.Contains(n.Line, want) {
				t.Fatalf("heard %q, want %q", n.Line, want)
			}
			return n
		case <-ctx.Done():
			t.Fatalf("never heard %q", want)
			return News{}
		}
	}

	for end := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		r.mu.Lock()
		n := len(r.subs)
		r.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the client never connected")
		}
	}
	r.Tell(work.cards[0])
	next("tags")
	srv.CloseClientConnections()
	r.Tell(work.cards[1])
	n := next("blue")

	if !c.Claim(ctx, n.ID) || c.Claim(ctx, n.ID) {
		t.Fatal("news must be told exactly once")
	}
	if _, err := c.Say(ctx, Words{Text: "darker"}); err != nil {
		t.Fatal(err)
	}
	if len(work.to) != 1 || work.to[0] != "pc/card-1" {
		t.Fatalf("the words went to %v, not to what the user just heard", work.to)
	}
	if _, err := c.Say(ctx, Words{Text: "x", URL: "http://localhost:9999/"}); err == nil {
		t.Fatal("an unknown page must be asked about")
	}
}
