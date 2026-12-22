package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A daemon that is started anew right after it heard the user, and before it
// could say so, hears it once.
func TestWordsHeardAsTheDaemonEndsAreHeardOnce(t *testing.T) {
	ctx := context.Background()
	h := hearing{make(chan string, 9)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return h, nil })
	defer m.Stop(ctx, "all")
	var cut atomic.Bool
	api := Handler(m)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && cut.CompareAndSwap(true, false) {
			api.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		api.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c := &HTTPClient{BaseURL: srv.URL}

	cut.Store(true)
	st, err := c.Spawn(ctx, SpawnSpec{Name: "shop", Cwd: t.TempDir(), InitialPrompt: "make it blue", Key: NewKey()})
	if err != nil {
		t.Fatal(err)
	}
	hears(t, h.heard, "make it blue")
	cut.Store(true)
	if _, err := c.Send(ctx, st.ID, SendRequest{Prompt: "add a cart", Mode: ModeQueue, Key: NewKey()}); err != nil {
		t.Fatal(err)
	}
	hears(t, h.heard, "add a cart")
	if all, _ := m.List(ctx); len(all) != 1 || all[0].Turn != 2 || all[0].QueueDepth != 0 {
		t.Fatalf("%+v", all)
	}
}
