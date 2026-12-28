package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/records"
)

// The lab was off when a talk ended, and the window is closed since: the
// background program alone gets it to the other machines.
func TestTheDaemonSendsOnATalkThatEndedOffline(t *testing.T) {
	e := newCLIEnv(t)
	got := make(chan string, 8)
	var on atomic.Bool
	lab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !on.Load() {
			http.Error(w, "off", http.StatusBadGateway)
			return
		}
		if body, _ := io.ReadAll(r.Body); len(body) > 0 {
			got <- string(body)
			return
		}
		_, _ = io.WriteString(w, "0\n")
	}))
	t.Cleanup(lab.Close)
	e.writeAxon(t, "http://127.0.0.1:1")
	f, err := os.OpenFile(filepath.Join(e.userDir, "axon.yaml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\nrecords:\n  clickhouse: " + lab.URL + "\n")
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	settings, err := axon.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := records.PutAll(t.Context(), runSink(settings), map[string][]byte{"sessions/axon/a.json": []byte(`{"say":"offline talk"}`)}); err != nil {
		t.Fatal(err)
	}
	on.Store(true)

	startAxonEnv(t, e.work)
	select {
	case body := <-got:
		if !strings.Contains(body, "offline talk") {
			t.Fatalf("sent %q", body)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the talk never left this machine")
	}
}
