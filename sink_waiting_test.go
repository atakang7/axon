package axon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// farDatabase is a ClickHouse that can be away, and says what it holds.
type farDatabase struct {
	mu    sync.Mutex
	away  bool
	asked int
	rows  []string
	saved time.Time // when it last got the chat that is asked about
}

func (d *farDatabase) set(f func()) { d.mu.Lock(); defer d.mu.Unlock(); f() }

func (d *farDatabase) all() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.rows, "\n")
}

func (d *farDatabase) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked++
	if d.away {
		http.Error(w, "away", http.StatusBadGateway)
		return
	}
	if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT") {
		if strings.Contains(string(body), "poison") {
			http.Error(w, "cannot parse", http.StatusBadRequest)
			return
		}
		d.rows = append(d.rows, string(body))
		return
	}
	ms := int64(0)
	if !d.saved.IsZero() {
		ms = d.saved.UnixMilli()
	}
	_, _ = io.WriteString(w, strconv.FormatInt(ms, 10)+"\n")
}

func far(t *testing.T) (*farDatabase, Sink) {
	t.Helper()
	t.Setenv("AXON_DATA_DIR", t.TempDir())
	d := &farDatabase{away: true}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	return d, SinkConfig{ClickHouse: srv.URL}.NewSink()
}

func put(t *testing.T, s Sink, name, data string) {
	t.Helper()
	if err := PutAll(context.Background(), s, map[string][]byte{name: []byte(data)}); err != nil {
		t.Fatal(err)
	}
}

func TestATalkEndedOfflineReachesTheOthersLater(t *testing.T) {
	d, s := far(t)
	put(t, s, "sessions/axon/a.json", `{"say":"offline talk"}`)
	put(t, s, "records/axon/pc/1.json", `{"run":"offline run"}`)
	put(t, s, "live/axon/pc/a", `{"beat":"long ago"}`)
	if err := SendWaiting(context.Background(), s); err == nil {
		t.Fatal("still away, yet sent")
	}
	d.set(func() { d.away = false })
	if err := SendWaiting(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	got := d.all()
	if !strings.Contains(got, "offline talk") || !strings.Contains(got, "offline run") {
		t.Fatalf("not sent on: %q", got)
	}
	if strings.Contains(got, "long ago") {
		t.Fatalf("an old sign of life was sent: %q", got)
	}
	var before int
	d.set(func() { before = d.asked })
	if err := SendWaiting(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	d.set(func() {
		if d.asked != before {
			t.Fatal("asked the database with nothing to send")
		}
	})
}

func TestTheNextThingSentTakesTheWaitingAlong(t *testing.T) {
	d, s := far(t)
	put(t, s, "sessions/axon/a.json", `{"say":"first a"}`)
	put(t, s, "sessions/axon/b.json", `{"say":"old b"}`)
	d.set(func() { d.away = false })
	put(t, s, "sessions/axon/b.json", `{"say":"new b"}`)
	got := d.all()
	if !strings.Contains(got, "first a") || !strings.Contains(got, "new b") || strings.Contains(got, "old b") {
		t.Fatalf("got %q", got)
	}
}

func TestATalkContinuedElsewhereIsNotPutBack(t *testing.T) {
	d, s := far(t)
	put(t, s, "sessions/axon/a.json", `{"say":"older"}`)
	d.set(func() { d.away, d.saved = false, time.Now().Add(time.Hour) })
	if err := SendWaiting(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if got := d.all(); got != "" {
		t.Fatalf("the newer copy was replaced: %q", got)
	}
}

func TestOneRefusedFileDoesNotHoldUpTheRest(t *testing.T) {
	d, s := far(t)
	put(t, s, "sessions/axon/a.json", `{"say":"poison"}`)
	put(t, s, "sessions/axon/b.json", `{"say":"fine"}`)
	d.set(func() { d.away = false })
	if err := SendWaiting(context.Background(), s); err == nil {
		t.Fatal("the refusal was not said")
	}
	if got := d.all(); !strings.Contains(got, "fine") {
		t.Fatalf("got %q", got)
	}
	if err := SendWaiting(context.Background(), s); err != nil {
		t.Fatalf("a refused file is sent again and again: %v", err)
	}
}
