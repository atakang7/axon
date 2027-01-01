package state

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/records"
)

func TestWriterBatchingOutageRecoveryAndDeadAgent(t *testing.T) {
	var mu sync.Mutex
	var inserted []Row
	var dbDown atomic.Bool
	var alive atomic.Bool
	alive.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if dbDown.Load() {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		q := r.URL.Query().Get("query")
		if strings.HasPrefix(q, "CREATE TABLE") {
			w.WriteHeader(http.StatusOK)
			return
		}
		if strings.HasPrefix(q, "INSERT INTO") {
			sc := bufio.NewScanner(r.Body)
			mu.Lock()
			for sc.Scan() {
				var wr wireRow
				if json.Unmarshal(sc.Bytes(), &wr) == nil {
					inserted = append(inserted, fromWire(wr))
				}
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	store := &ClickHouseStore{DB: records.ClickHouseSink{URL: srv.URL}, Table: "ailog.agent_state_test"}
	w := NewWriter(WriterOptions{
		Machine:           "test-box",
		StateDir:          stateDir,
		Store:             store,
		PIDAlive:          func(int) bool { return alive.Load() },
		FlushDelay:        50 * time.Millisecond,
		WatchInterval:     60 * time.Millisecond,
		HeartbeatInterval: 200 * time.Millisecond,
		RetryDelay:        60 * time.Millisecond,
	})

	// 1. Cut DB while recording 10 rapid transitions -> Record must stay fast (non-blocking).
	dbDown.Store(true)
	start := time.Now()
	for i := 0; i < 10; i++ {
		w.Record(Row{
			AgentID:   "test-box:4242",
			SessionID: "sess-1",
			AgentName: "coder",
			App:       "terminal",
			State:     Working,
			Step:      "bash",
		}, 4242)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Record blocked during DB outage: took %v", elapsed)
	}

	// 2. Kill agent process -> writer must notice and emit unknown automatically.
	alive.Store(false)
	deadline := time.Now().Add(2 * time.Second)
	sawUnknown := false
	for time.Now().Before(deadline) {
		for _, r := range w.LocalStateNow(time.Now().UTC(), 30*time.Second) {
			if r.AgentID == "test-box:4242" && r.State == Unknown {
				sawUnknown = true
				break
			}
		}
		if sawUnknown {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !sawUnknown {
		t.Fatalf("dead agent was not marked unknown: %+v", w.LocalStateNow(time.Now().UTC(), 30*time.Second))
	}

	// 3. Bring DB back -> all queued rows must arrive in strict seq order.
	dbDown.Store(false)
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	var agentSeqs []uint64
	var lastState State
	for _, r := range inserted {
		if r.AgentID == "test-box:4242" {
			agentSeqs = append(agentSeqs, r.Seq)
			lastState = r.State
		}
	}
	if len(agentSeqs) != 11 {
		t.Fatalf("expected 11 rows (10 working + 1 unknown) after recovery, got %d: %v", len(agentSeqs), agentSeqs)
	}
	for i, s := range agentSeqs {
		if s != uint64(i+1) {
			t.Fatalf("seq out of order at %d: got %d, want %d (%v)", i, s, i+1, agentSeqs)
		}
	}
	if lastState != Unknown {
		t.Fatalf("last state = %q, want unknown", lastState)
	}

	// 4. Reopen Writer with same StateDir -> seq must continue strictly increasing (12).
	w2 := NewWriter(WriterOptions{
		Machine:  "test-box",
		StateDir: stateDir,
	})
	defer w2.Close()
	rNext := w2.Record(Row{AgentID: "test-box:4242", App: "terminal", State: Starting}, 0)
	if rNext.Seq != 12 {
		t.Fatalf("after restart seq = %d, want 12", rNext.Seq)
	}
}
