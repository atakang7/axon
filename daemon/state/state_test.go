package state

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/secrets"
	"github.com/atakang7/axon/v2/internal/records"
)

func TestValidAndActiveStates(t *testing.T) {
	for _, s := range []State{Starting, Working, NeedsYou, Idle, Done, Failed, Unknown} {
		if !Valid(s) {
			t.Errorf("Valid(%q) = false, want true", s)
		}
	}
	if Valid("bogus") {
		t.Error("Valid(bogus) = true, want false")
	}
	for _, s := range []State{Starting, Working, NeedsYou, Idle} {
		if !IsActive(s) {
			t.Errorf("IsActive(%q) = false, want true", s)
		}
	}
	for _, s := range []State{Done, Failed, Unknown} {
		if IsActive(s) {
			t.Errorf("IsActive(%q) = true, want false", s)
		}
	}
}

func TestScrubRemovesSecretsAndNewlines(t *testing.T) {
	redactor := secrets.Cleaner("")
	r := Scrub(Row{
		Question: "run curl -H 'Authorization: Bearer sk-secretvalue1234567890abcd'\nwith extra line",
		Reason:   "failed: token=ghp_1234567890abcdefghij123456\nstack trace",
		Step:     "bash\n",
	}, redactor)
	if strings.Contains(r.Question, "sk-secretvalue") || strings.Contains(r.Question, "\n") {
		t.Fatalf("Question not scrubbed: %q", r.Question)
	}
	if strings.Contains(r.Reason, "ghp_123456") || strings.Contains(r.Reason, "\n") {
		t.Fatalf("Reason not scrubbed: %q", r.Reason)
	}
	if r.Step != "bash" {
		t.Fatalf("Step = %q, want bash", r.Step)
	}
}

func TestResolveNowSeqBeatsClockAndDeduplicates(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	rows := []Row{
		// Daemon heartbeats: machine-a alive, machine-b silent
		{AgentID: DaemonAgentID("machine-a"), Machine: "machine-a", App: AppDaemon, State: Idle, At: now.Add(-5 * time.Second), Seq: 10},
		{AgentID: DaemonAgentID("machine-b"), Machine: "machine-b", App: AppDaemon, State: Idle, At: now.Add(-2 * time.Minute), Seq: 4},
		// Agent on machine-a: seq 2 has an EARLIER clock than seq 1 (skewed clock), seq 2 must still win.
		{AgentID: "machine-a:100", Machine: "machine-a", App: "terminal", State: Working, Step: "bash", At: now.Add(5 * time.Minute), Seq: 1},
		{AgentID: "machine-a:100", Machine: "machine-a", App: "terminal", State: Idle, At: now.Add(-10 * time.Second), Seq: 2},
		// Duplicate of seq 2
		{AgentID: "machine-a:100", Machine: "machine-a", App: "terminal", State: Idle, At: now.Add(-10 * time.Second), Seq: 2},
		// Active agent on silent machine-b -> must become unknown
		{AgentID: "machine-b:200", Machine: "machine-b", App: "worker", State: Working, Step: "read_file", At: now.Add(-2 * time.Minute), Seq: 3},
		// Already done agent on silent machine-b -> stays done
		{AgentID: "machine-b:201", Machine: "machine-b", App: "prompt", State: Done, At: now.Add(-3 * time.Minute), Seq: 5},
	}

	got := ResolveNow(rows, now, 30*time.Second)
	if len(got) != 3 {
		t.Fatalf("got %d agents, want 3: %+v", len(got), got)
	}
	byID := map[string]Row{}
	for _, r := range got {
		byID[r.AgentID] = r
	}
	if byID["machine-a:100"].State != Idle || byID["machine-a:100"].Seq != 2 {
		t.Fatalf("machine-a:100 = %+v, want idle seq=2", byID["machine-a:100"])
	}
	if byID["machine-b:200"].State != Unknown || byID["machine-b:200"].Step != "" {
		t.Fatalf("machine-b:200 = %+v, want unknown with empty step", byID["machine-b:200"])
	}
	if byID["machine-b:201"].State != Done {
		t.Fatalf("machine-b:201 = %+v, want done", byID["machine-b:201"])
	}
}

func TestStoreInsertStateNowAndSince(t *testing.T) {
	var mu sync.Mutex
	var stored []Row
	var createdDDL string
	baseTime := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(q, "CREATE TABLE"):
			createdDDL = q
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(q, "INSERT INTO"):
			sc := bufio.NewScanner(r.Body)
			for sc.Scan() {
				var wr wireRow
				if err := json.Unmarshal(sc.Bytes(), &wr); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				row := fromWire(wr)
				row.RecordedAt = baseTime.Add(time.Duration(len(stored)+1) * time.Second)
				stored = append(stored, row)
			}
			w.WriteHeader(http.StatusOK)
		case strings.Contains(q, "GROUP BY agent_id\n"):
			// Return latest per agent_id by seq (simulating ClickHouse argMax(..., seq))
			latest := map[string]Row{}
			for _, row := range stored {
				if cur, ok := latest[row.AgentID]; !ok || row.Seq > cur.Seq {
					latest[row.AgentID] = row
				}
			}
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			for _, row := range latest {
				wr := toWire(row)
				wr.Seq = formatSeq(row.Seq)
				wr.RecordedAt = formatCHTime(row.RecordedAt)
				_ = enc.Encode(wr)
			}
			_, _ = w.Write(buf.Bytes())
		case strings.Contains(q, "WHERE recorded_at >"):
			after := parseCHTime(r.URL.Query().Get("param_after"))
			seen := map[string]bool{}
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			for _, row := range stored {
				if !row.RecordedAt.After(after) {
					continue
				}
				key := row.AgentID + ":" + formatSeq(row.Seq)
				if seen[key] {
					continue
				}
				seen[key] = true
				wr := toWire(row)
				wr.Seq = formatSeq(row.Seq)
				wr.RecordedAt = formatCHTime(row.RecordedAt)
				_ = enc.Encode(wr)
			}
			_, _ = w.Write(buf.Bytes())
		default:
			http.Error(w, "unexpected query: "+q, http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	store := &ClickHouseStore{
		DB:    records.ClickHouseSink{URL: srv.URL, User: "test"},
		Table: "ailog.agent_state_test",
	}
	ctx := context.Background()

	if err := store.EnsureTable(ctx); err != nil {
		t.Fatalf("EnsureTable: %v", err)
	}
	if !strings.Contains(createdDDL, "ReplacingMergeTree()") || !strings.Contains(createdDDL, "ORDER BY (agent_id, seq)") {
		t.Fatalf("unexpected DDL:\n%s", createdDDL)
	}

	batch := []Row{
		{AgentID: DaemonAgentID("m1"), Machine: "m1", App: AppDaemon, State: Idle, At: baseTime, Seq: 1},
		{AgentID: "m1:10", Machine: "m1", SessionID: "s1", AgentName: "coder", App: "terminal", State: Starting, At: baseTime, Seq: 1},
		{AgentID: "m1:10", Machine: "m1", SessionID: "s1", AgentName: "coder", App: "terminal", State: Working, Step: "bash", StepStartedAt: baseTime, TraceID: "tr1", At: baseTime, Seq: 2},
		// Duplicate delivery of seq 2
		{AgentID: "m1:10", Machine: "m1", SessionID: "s1", AgentName: "coder", App: "terminal", State: Working, Step: "bash", StepStartedAt: baseTime, TraceID: "tr1", At: baseTime, Seq: 2},
	}
	if err := store.Insert(ctx, batch); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	nowRows, err := store.StateNow(ctx, baseTime.Add(5*time.Second), 30*time.Second)
	if err != nil {
		t.Fatalf("StateNow: %v", err)
	}
	if len(nowRows) != 1 || nowRows[0].State != Working || nowRows[0].Step != "bash" || nowRows[0].Seq != 2 {
		t.Fatalf("StateNow = %+v, want 1 working(bash) seq=2", nowRows)
	}

	// Catch-up stream after baseTime+1s (skipping daemon row at +1s)
	streamRows, err := store.Since(ctx, baseTime.Add(1*time.Second), 100)
	if err != nil {
		t.Fatalf("Since: %v", err)
	}
	if len(streamRows) != 2 {
		t.Fatalf("Since returned %d rows, want 2 deduplicated rows: %+v", len(streamRows), streamRows)
	}
	if streamRows[0].Seq != 1 || streamRows[1].Seq != 2 {
		t.Fatalf("Since order = [%d, %d], want [1, 2]", streamRows[0].Seq, streamRows[1].Seq)
	}
}

func formatSeq(n uint64) string {
	return json.Number(strings.TrimSpace(string(mustJSON(n)))).String()
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
