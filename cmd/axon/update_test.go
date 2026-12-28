package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// While axon runs, a new release is announced once and nothing is installed.
func TestWatchReleasesOnlyAsks(t *testing.T) {
	var tag atomic.Value
	tag.Store(version0)
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/"+tag.Load().(string), http.StatusFound)
	})
	mux.HandleFunc("/releases/tag/", func(http.ResponseWriter, *http.Request) {})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("AXON_RELEASE_API", srv.URL+"/releases/latest")
	old := version
	version = version0
	defer func() { version = old }()

	ctx, cancel := context.WithCancel(context.Background())
	tick, said, done := make(chan time.Time), make(chan string, 4), make(chan struct{})
	go func() {
		watchReleases(ctx, tick, func(s string) { said <- s }, func() string { return "axon updated: v1.0.0 -> v1.1.0" })
		close(done)
	}()
	tick <- time.Time{}
	tick <- time.Time{} // the first check is over once the second tick is taken
	cancel()
	<-done
	if len(said) != 0 {
		t.Fatalf("announced the running version: %q", <-said)
	}

	tag.Store("v1.1.0")
	ctx, cancel = context.WithCancel(context.Background())
	done = make(chan struct{})
	go func() {
		watchReleases(ctx, tick, func(s string) { said <- s }, func() string { return "axon updated: v1.0.0 -> v1.1.0" })
		close(done)
	}()
	for range 3 {
		tick <- time.Time{}
	}
	cancel()
	<-done
	if len(said) != 1 {
		t.Fatalf("said %d times, want once", len(said))
	}
	if s := <-said; !strings.Contains(s, "v1.1.0") {
		t.Errorf("said %q", s)
	}
}

const version0 = "v1.0.0"
