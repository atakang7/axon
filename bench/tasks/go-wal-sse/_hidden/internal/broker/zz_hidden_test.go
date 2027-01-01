package broker_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"walsse/internal/broker"
	"walsse/internal/wal"
)

type sseMsg struct {
	ID    uint64
	Event string
	Data  string
}

func readSSE(r *bufio.Reader) (sseMsg, error) {
	var msg sseMsg
	var dataLines []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return msg, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if msg.ID != 0 || msg.Event != "" || len(dataLines) > 0 {
				msg.Data = strings.Join(dataLines, "\n")
				return msg, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "id:"); ok {
			id, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return msg, fmt.Errorf("bad id %q: %w", v, err)
			}
			msg.ID = id
		} else if v, ok := strings.CutPrefix(line, "event:"); ok {
			msg.Event = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "data:"); ok {
			if strings.HasPrefix(v, " ") {
				v = v[1:]
			}
			dataLines = append(dataLines, v)
		}
	}
}

func postEvent(t *testing.T, baseURL, topic, data string) wal.Event {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"topic": topic, "data": data})
	resp, err := http.Post(baseURL+"/events", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /events: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /events status=%d body=%s", resp.StatusCode, string(b))
	}
	var ev wal.Event
	if err := json.NewDecoder(resp.Body).Decode(&ev); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	return ev
}

func TestHiddenWALDurabilityAndReopen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "test.wal")
	l, err := wal.Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	e1, err := l.Append("orders", "first")
	if err != nil {
		t.Fatalf("Append 1: %v", err)
	}
	e2, err := l.Append("billing", "second")
	if err != nil {
		t.Fatalf("Append 2: %v", err)
	}
	if e1.ID != 1 || e2.ID != 2 || e1.Timestamp <= 0 {
		t.Fatalf("unexpected events: %+v %+v", e1, e2)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	l2, err := wal.Open(p)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer l2.Close()

	all, err := l2.Replay(0, "")
	if err != nil || len(all) != 2 || all[0].Data != "first" || all[1].Data != "second" {
		t.Fatalf("Replay after reopen: err=%v got=%+v", err, all)
	}
	e3, err := l2.Append("orders", "third")
	if err != nil || e3.ID != 3 {
		t.Fatalf("Append 3: err=%v ev=%+v", err, e3)
	}
}

func TestHiddenWALTornWriteRecovery(t *testing.T) {
	p := filepath.Join(t.TempDir(), "torn.wal")
	l, err := wal.Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for i := 1; i <= 5; i++ {
		if _, err := l.Append("t", fmt.Sprintf("msg-%d", i)); err != nil {
			t.Fatalf("Append %d: %v", i, err)
		}
	}
	_ = l.Close()

	// Append torn garbage bytes to simulate mid-write crash.
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	_, _ = f.Write([]byte{0x00, 0x00, 0x00, 0x99, 0xde, 0xad, 0xbe, 0xef, 0x01, 0x02})
	_ = f.Close()

	l2, err := wal.Open(p)
	if err != nil {
		t.Fatalf("Reopen after torn write: %v", err)
	}
	evs, err := l2.Replay(0, "")
	if err != nil || len(evs) != 5 {
		t.Fatalf("expected 5 recovered events, got len=%d err=%v", len(evs), err)
	}
	e6, err := l2.Append("t", "msg-6")
	if err != nil || e6.ID != 6 {
		t.Fatalf("Append 6 after recovery: err=%v ev=%+v", err, e6)
	}
	_ = l2.Close()

	l3, err := wal.Open(p)
	if err != nil {
		t.Fatalf("Reopen 3: %v", err)
	}
	defer l3.Close()
	evs3, err := l3.Replay(0, "")
	if err != nil || len(evs3) != 6 || evs3[5].Data != "msg-6" {
		t.Fatalf("expected 6 events after 2nd reopen, got len=%d err=%v", len(evs3), err)
	}
}

func TestHiddenWALConcurrentAppendReplay(t *testing.T) {
	p := filepath.Join(t.TempDir(), "conc.wal")
	l, err := wal.Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer l.Close()

	const workers = 16
	const perWorker = 15
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if _, err := l.Append("conc", fmt.Sprintf("w%d-%d", id, i)); err != nil {
					t.Errorf("append: %v", err)
				}
				if i%5 == 0 {
					_, _ = l.Replay(0, "conc")
				}
			}
		}(w)
	}
	wg.Wait()

	evs, err := l.Replay(0, "")
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	want := workers * perWorker
	if len(evs) != want {
		t.Fatalf("got %d events, want %d", len(evs), want)
	}
	for i, ev := range evs {
		if ev.ID != uint64(i+1) {
			t.Fatalf("gap/order error at idx %d: got ID %d", i, ev.ID)
		}
	}
}

func TestHiddenHTTPPostAndGetValidation(t *testing.T) {
	l, err := wal.Open(filepath.Join(t.TempDir(), "http.wal"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer l.Close()
	b := broker.New(l)
	defer b.Close()
	srv := httptest.NewServer(b)
	defer srv.Close()

	// Empty GET /events must return [] not null
	resp, err := http.Get(srv.URL + "/events")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /events empty: err=%v status=%v", err, resp)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(raw), "[]") {
		t.Fatalf("expected empty JSON array [], got: %s", string(raw))
	}

	// Bad POSTs -> 400
	for _, body := range []string{`{bad json`, `{"topic":"","data":"x"}`, `{"topic":"   ","data":"x"}`} {
		r, err := http.Post(srv.URL+"/events", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST bad: %v", err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", body, r.StatusCode)
		}
	}

	// Bad after -> 400
	r, err := http.Get(srv.URL + "/events?after=-5")
	if err != nil {
		t.Fatalf("GET bad after: %v", err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for after=-5, got %d", r.StatusCode)
	}

	// Valid POSTs + filtered GET
	postEvent(t, srv.URL, "orders", "o1")
	postEvent(t, srv.URL, "users", "u1")
	postEvent(t, srv.URL, "orders", "o2")

	r2, err := http.Get(srv.URL + "/events?after=1&topic=orders")
	if err != nil || r2.StatusCode != 200 {
		t.Fatalf("GET filtered: err=%v", err)
	}
	defer r2.Body.Close()
	var out struct {
		Events []wal.Event `json:"events"`
	}
	if err := json.NewDecoder(r2.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Events) != 1 || out.Events[0].ID != 3 || out.Events[0].Data != "o2" {
		t.Fatalf("unexpected filtered events: %+v", out.Events)
	}
}

func TestHiddenSSELiveStreamAndTopicFilter(t *testing.T) {
	l, err := wal.Open(filepath.Join(t.TempDir(), "sse1.wal"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer l.Close()
	b := broker.New(l)
	defer b.Close()
	srv := httptest.NewServer(b)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/stream?topic=orders", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /stream: %v", err)
	}
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("bad content-type: %q", resp.Header.Get("Content-Type"))
	}

	time.Sleep(50 * time.Millisecond)
	postEvent(t, srv.URL, "users", "ignore-me")
	postEvent(t, srv.URL, "orders", "buy-1")
	postEvent(t, srv.URL, "orders", "buy-2")

	br := bufio.NewReader(resp.Body)
	m1, err := readSSE(br)
	if err != nil || m1.ID != 2 || m1.Event != "orders" || m1.Data != "buy-1" {
		t.Fatalf("m1 mismatch: err=%v msg=%+v", err, m1)
	}
	m2, err := readSSE(br)
	if err != nil || m2.ID != 3 || m2.Event != "orders" || m2.Data != "buy-2" {
		t.Fatalf("m2 mismatch: err=%v msg=%+v", err, m2)
	}
}

func TestHiddenSSELastEventIDReplayNoDupNoGap(t *testing.T) {
	l, err := wal.Open(filepath.Join(t.TempDir(), "sse2.wal"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer l.Close()
	b := broker.New(l)
	defer b.Close()
	srv := httptest.NewServer(b)
	defer srv.Close()

	for i := 1; i <= 10; i++ {
		postEvent(t, srv.URL, "ticks", fmt.Sprintf("t-%d", i))
	}

	// Bad Last-Event-ID -> 400
	badReq, _ := http.NewRequest("GET", srv.URL+"/stream", nil)
	badReq.Header.Set("Last-Event-ID", "not-a-number")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("bad Last-Event-ID req: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad Last-Event-ID, got %d", badResp.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/stream", nil)
	req.Header.Set("Last-Event-ID", "4")

	// Concurrently publish 11..25 while subscriber connects & replays 5..10
	donePub := make(chan struct{})
	go func() {
		defer close(donePub)
		for i := 11; i <= 25; i++ {
			postEvent(t, srv.URL, "ticks", fmt.Sprintf("t-%d", i))
			time.Sleep(2 * time.Millisecond)
		}
	}()

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /stream replay: %v", err)
	}
	defer resp.Body.Close()

	br := bufio.NewReader(resp.Body)
	for want := uint64(5); want <= 25; want++ {
		m, err := readSSE(br)
		if err != nil {
			t.Fatalf("readSSE at want=%d: %v", want, err)
		}
		if m.ID != want || m.Data != fmt.Sprintf("t-%d", want) {
			t.Fatalf("got ID=%d data=%q, want ID=%d", m.ID, m.Data, want)
		}
	}
	<-donePub
}

func TestHiddenSSEMultiLineData(t *testing.T) {
	l, err := wal.Open(filepath.Join(t.TempDir(), "sse3.wal"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer l.Close()
	b := broker.New(l)
	defer b.Close()
	srv := httptest.NewServer(b)
	defer srv.Close()

	postEvent(t, srv.URL, "notes", "line1\nline2\nline3")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/stream?after=0", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /stream: %v", err)
	}
	defer resp.Body.Close()

	m, err := readSSE(bufio.NewReader(resp.Body))
	if err != nil {
		t.Fatalf("readSSE: %v", err)
	}
	if m.Data != "line1\nline2\nline3" {
		t.Fatalf("multi-line data corrupted: got %q", m.Data)
	}
}

func TestHiddenSSESlowClientDoesNotBlock(t *testing.T) {
	l, err := wal.Open(filepath.Join(t.TempDir(), "sse4.wal"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer l.Close()
	b := broker.New(l)
	defer b.Close()
	srv := httptest.NewServer(b)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Slow subscriber: opens stream and never reads from resp.Body
	slowReq, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/stream", nil)
	slowResp, err := http.DefaultClient.Do(slowReq)
	if err != nil {
		t.Fatalf("slow stream: %v", err)
	}
	defer slowResp.Body.Close()

	// Fast subscriber
	fastReq, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/stream", nil)
	fastResp, err := http.DefaultClient.Do(fastReq)
	if err != nil {
		t.Fatalf("fast stream: %v", err)
	}
	defer fastResp.Body.Close()

	fastGot := make(chan sseMsg, 200)
	go func() {
		br := bufio.NewReader(fastResp.Body)
		for {
			m, err := readSSE(br)
			if err != nil {
				return
			}
			fastGot <- m
		}
	}()

	time.Sleep(50 * time.Millisecond)
	t0 := time.Now()
	const count = 150
	for i := 1; i <= count; i++ {
		postEvent(t, srv.URL, "burst", strings.Repeat("x", 1024))
	}
	if time.Since(t0) > 4*time.Second {
		t.Fatalf("POST /events blocked by slow client: took %v", time.Since(t0))
	}

	// Fast subscriber must receive the final event promptly
	deadline := time.After(3 * time.Second)
	for {
		select {
		case m := <-fastGot:
			if m.ID == count {
				return
			}
		case <-deadline:
			t.Fatalf("fast subscriber did not receive event %d", count)
		}
	}
}

func TestHiddenSSEClientDisconnectAndBrokerClose(t *testing.T) {
	l, err := wal.Open(filepath.Join(t.TempDir(), "sse5.wal"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer l.Close()
	b := broker.New(l)
	srv := httptest.NewServer(b)

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /stream: %v", err)
	}
	cancel()
	resp.Body.Close()

	// Second subscriber stays open until Broker.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, "GET", srv.URL+"/stream", nil)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("GET /stream 2: %v", err)
	}
	defer resp2.Body.Close()

	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, resp2.Body)
		close(closed)
	}()

	time.Sleep(50 * time.Millisecond)
	_ = b.Close()

	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatalf("Broker.Close() did not close active SSE stream")
	}
	srv.Close()
}

func TestHiddenRestartRecoveryEndToEnd(t *testing.T) {
	p := filepath.Join(t.TempDir(), "e2e.wal")
	l1, err := wal.Open(p)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	b1 := broker.New(l1)
	s1 := httptest.NewServer(b1)
	postEvent(t, s1.URL, "deploy", "v1")
	postEvent(t, s1.URL, "deploy", "v2")
	_ = b1.Close()
	s1.Close()
	_ = l1.Close()

	l2, err := wal.Open(p)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	defer l2.Close()
	b2 := broker.New(l2)
	defer b2.Close()
	s2 := httptest.NewServer(b2)
	defer s2.Close()

	ev3 := postEvent(t, s2.URL, "deploy", "v3")
	if ev3.ID != 3 {
		t.Fatalf("expected ID 3 after restart, got %d", ev3.ID)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", s2.URL+"/stream", nil)
	req.Header.Set("Last-Event-ID", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /stream after restart: %v", err)
	}
	defer resp.Body.Close()

	br := bufio.NewReader(resp.Body)
	m2, err := readSSE(br)
	if err != nil || m2.ID != 2 || m2.Data != "v2" {
		t.Fatalf("m2: err=%v msg=%+v", err, m2)
	}
	m3, err := readSSE(br)
	if err != nil || m3.ID != 3 || m3.Data != "v3" {
		t.Fatalf("m3: err=%v msg=%+v", err, m3)
	}
}
