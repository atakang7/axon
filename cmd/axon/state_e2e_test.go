package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/coder/presence"
	"github.com/atakang7/axon/v2/daemon"
	"github.com/atakang7/axon/v2/daemon/relay"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/internal/records"
	axon "github.com/atakang7/axon/v2/runtime"
)

// fakeCH is an in-process ClickHouse HTTP simulator backing state_e2e_test.go
// with ReplacingMergeTree(agent_id, seq) semantics and toggleable outage mode.
type fakeCH struct {
	mu      sync.Mutex
	rows    []state.Row
	down    atomic.Bool
	srv     *httptest.Server
	baseNow time.Time
}

func newFakeCH(t *testing.T) *fakeCH {
	t.Helper()
	fc := &fakeCH{baseNow: time.Now().UTC()}
	fc.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fc.down.Load() {
			http.Error(w, "clickhouse unavailable", http.StatusServiceUnavailable)
			return
		}
		q := r.URL.Query().Get("query")
		fc.mu.Lock()
		defer fc.mu.Unlock()
		switch {
		case strings.HasPrefix(q, "CREATE TABLE"):
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(q, "INSERT INTO"):
			sc := bufio.NewScanner(r.Body)
			for sc.Scan() {
				var wire struct {
					AgentID       string `json:"agent_id"`
					Machine       string `json:"machine"`
					SessionID     string `json:"session_id"`
					AgentName     string `json:"agent_name"`
					App           string `json:"app"`
					State         string `json:"state"`
					Step          string `json:"step"`
					StepStartedAt string `json:"step_started_at"`
					QuestionID    string `json:"question_id"`
					Question      string `json:"question"`
					Reason        string `json:"reason"`
					TraceID       string `json:"trace_id"`
					At            string `json:"at"`
					Seq           uint64 `json:"seq"`
				}
				if json.Unmarshal(sc.Bytes(), &wire) != nil || wire.AgentID == "" {
					continue
				}
				row := state.Row{
					AgentID:    wire.AgentID,
					Machine:    wire.Machine,
					SessionID:  wire.SessionID,
					AgentName:  wire.AgentName,
					App:        wire.App,
					State:      state.State(wire.State),
					Step:       wire.Step,
					QuestionID: wire.QuestionID,
					Question:   wire.Question,
					Reason:     wire.Reason,
					TraceID:    wire.TraceID,
					Seq:        wire.Seq,
					RecordedAt: time.Now().UTC(),
				}
				if pt, err := time.ParseInLocation("2006-01-02 15:04:05.000", wire.At, time.UTC); err == nil {
					row.At = pt
				}
				if wire.StepStartedAt != "" && !strings.HasPrefix(wire.StepStartedAt, "1970-01-01") {
					if pt, err := time.ParseInLocation("2006-01-02 15:04:05.000", wire.StepStartedAt, time.UTC); err == nil {
						row.StepStartedAt = pt
					}
				}
				fc.rows = append(fc.rows, row)
			}
			w.WriteHeader(http.StatusOK)
		case strings.Contains(q, "GROUP BY agent_id"):
			latest := map[string]state.Row{}
			for _, row := range fc.rows {
				if cur, ok := latest[row.AgentID]; !ok || row.Seq > cur.Seq {
					latest[row.AgentID] = row
				}
			}
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			for _, row := range latest {
				out := map[string]any{
					"agent_id":        row.AgentID,
					"machine":         row.Machine,
					"session_id":      row.SessionID,
					"agent_name":      row.AgentName,
					"app":             row.App,
					"state":           string(row.State),
					"step":            row.Step,
					"step_started_at": formatTestCHTime(row.StepStartedAt),
					"question_id":     row.QuestionID,
					"question":        row.Question,
					"reason":          row.Reason,
					"trace_id":        row.TraceID,
					"at":              formatTestCHTime(row.At),
					"seq":             row.Seq,
					"recorded_at":     formatTestCHTime(row.RecordedAt),
				}
				_ = enc.Encode(out)
			}
			_, _ = w.Write(buf.Bytes())
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(fc.srv.Close)
	return fc
}

func formatTestCHTime(t time.Time) string {
	if t.IsZero() {
		return "1970-01-01 00:00:00.000"
	}
	return t.UTC().Format("2006-01-02 15:04:05.000")
}

func (fc *fakeCH) store() *state.ClickHouseStore {
	return &state.ClickHouseStore{
		DB:    records.ClickHouseSink{URL: fc.srv.URL, User: "test"},
		Table: "ailog.agent_state_test",
	}
}

type e2eScriptModel struct {
	mu      sync.Mutex
	replies []axon.Msg
	i       int
}

func (m *e2eScriptModel) Complete(_ context.Context, _ axon.Request) (*axon.Msg, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.i >= len(m.replies) {
		return &axon.Msg{Role: "assistant", Content: "done"}, nil
	}
	r := m.replies[m.i]
	m.i++
	return &r, nil
}

// TestStateE2E_LiveLifecycle covers:
// 1. Long-running tool shows working + tool name within 2s while still running
// 2. Permission question shows needs_you; answering returns to working
// 3. Killing an agent process marks it unknown automatically
// 4. Stopping a daemon makes another machine's reader see its agents as unknown
// 5. Cutting DB while working: zero slowdown, all rows arrive in order once back
// 6. Two agents on two daemons: one query shows both correctly
// 7. Voice transitions (listen -> think -> idle) appear with right states
func TestStateE2E_LiveLifecycle(t *testing.T) {
	fc := newFakeCH(t)
	ctx := context.Background()

	// Start Daemon A on a test TLS port
	keysA, err := trust.Open(t.TempDir(), "machine-a")
	if err != nil {
		t.Fatal(err)
	}
	writerA := state.NewWriter(state.WriterOptions{
		Machine:           "machine-a",
		StateDir:          t.TempDir(),
		Store:             fc.store(),
		PIDAlive:          proctree.PIDAlive,
		FlushDelay:        100 * time.Millisecond,
		WatchInterval:     150 * time.Millisecond,
		HeartbeatInterval: 300 * time.Millisecond,
		RetryDelay:        100 * time.Millisecond,
	})
	defer writerA.Close()
	relA := relay.NewServer(nil, nil)
	daemonA := &daemon.Daemon{
		Name:        "machine-a",
		Keys:        keysA,
		StateDir:    t.TempDir(),
		StateWriter: writerA,
		StateStore:  fc.store(),
		Relay:       relA,
	}
	srvA := httptest.NewUnstartedServer(daemonA.Handler())
	srvA.TLS = keysA.ServerTLS()
	srvA.StartTLS()
	defer srvA.Close()
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(srvA.URL, "https://"))

	cliA := keysA.Client(5 * time.Second)
	queryState := func(srvURL string, cli *http.Client) []state.Row {
		resp, err := cli.Get(srvURL + "/v1/state")
		if err != nil {
			t.Fatalf("GET /v1/state: %v", err)
		}
		defer resp.Body.Close()
		var out struct {
			Agents []state.Row `json:"agents"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Agents
	}

	// 1. Long-running tool -> state shows working + "slow_tool" within 2s while still running.
	toolStarted := make(chan struct{})
	releaseTool := make(chan struct{})
	tc := axon.ToolCall{ID: "tc1", Type: "function"}
	tc.Function.Name = "slow_tool"
	tc.Function.Arguments = `{}`
	ag, err := axon.New(axon.Config{
		Model:        &e2eScriptModel{replies: []axon.Msg{{Role: "assistant", ToolCalls: []axon.ToolCall{tc}}, {Role: "assistant", Content: "finished"}}},
		SystemPrompt: "test",
		Cwd:          t.TempDir(),
		OnActivity:   presence.Announce(&home.Home{URL: srvA.URL, HTTP: cliA}),
		Tools: []axon.Tool{{
			Name:   "slow_tool",
			Schema: map[string]any{"type": "object"},
			Fn: func(context.Context, json.RawMessage) (string, error) {
				close(toolStarted)
				<-releaseTool
				return "ok", nil
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	stepDone := make(chan error, 1)
	go func() {
		_, err := ag.Step(ctx, "run slow tool")
		stepDone <- err
	}()
	<-toolStarted

	sawWorking := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		for _, r := range queryState(srvA.URL, cliA) {
			if r.State == state.Working && r.Step == "slow_tool" {
				sawWorking = true
				break
			}
		}
		if sawWorking {
			break
		}
	}
	close(releaseTool)
	if err := <-stepDone; err != nil {
		t.Fatalf("Step: %v", err)
	}
	ag.Close()
	if !sawWorking {
		t.Fatalf("did not see working(slow_tool) within 2s: %+v", queryState(srvA.URL, cliA))
	}

	// 2. Permission question -> needs_you appears; answering from another window -> working again.
	ansCh := make(chan string, 1)
	go func() {
		opt, _, _ := relA.Ask(ctx, "coder", "", "q-e2e-1", acp.Question{
			SessionID: "s-perm",
			ToolCall:  acp.Update{Title: "run shell command"},
		})
		ansCh <- opt
	}()
	sawNeedsYou := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
		for _, r := range queryState(srvA.URL, cliA) {
			if r.State == state.NeedsYou && r.QuestionID == "q-e2e-1" {
				sawNeedsYou = true
				break
			}
		}
		if sawNeedsYou {
			break
		}
	}
	if !sawNeedsYou {
		t.Fatalf("did not see needs_you for q-e2e-1: %+v", queryState(srvA.URL, cliA))
	}
	// Answer from another window via relay
	ansBody, _ := json.Marshal(home.Answer{QuestionID: "q-e2e-1", OptionID: "allow_once"})
	ansResp, err := cliA.Post(srvA.URL+"/v1/relay/answer", "application/json", bytes.NewReader(ansBody))
	if err != nil || ansResp.StatusCode != http.StatusNoContent {
		t.Fatalf("answer relay: err=%v resp=%v", err, ansResp)
	}
	ansResp.Body.Close()
	<-ansCh
	sawBackToWorking := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
		for _, r := range queryState(srvA.URL, cliA) {
			if r.AgentID == "machine-a:coder" && r.State == state.Working {
				sawBackToWorking = true
				break
			}
		}
		if sawBackToWorking {
			break
		}
	}
	if !sawBackToWorking {
		t.Fatalf("agent did not return to working after answer: %+v", queryState(srvA.URL, cliA))
	}

	// 3. Kill a real OS child process -> daemon notices and writes unknown.
	var sleeper *exec.Cmd
	if runtime.GOOS == "windows" {
		sleeper = exec.Command("powershell", "-NoProfile", "-Command", "Start-Sleep -Seconds 30")
	} else {
		sleeper = exec.Command("sleep", "30")
	}
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	pid := sleeper.Process.Pid
	report(srvA.URL, cliA, state.Row{
		AgentID:   "machine-a:victim",
		Machine:   "machine-a",
		AgentName: "victim",
		App:       "terminal",
		State:     state.Working,
		Step:      "bash",
	}, pid)
	_ = sleeper.Process.Kill()
	_, _ = sleeper.Process.Wait()

	sawDeadUnknown := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		for _, r := range queryState(srvA.URL, cliA) {
			if r.AgentID == "machine-a:victim" && r.State == state.Unknown {
				sawDeadUnknown = true
				break
			}
		}
		if sawDeadUnknown {
			break
		}
	}
	if !sawDeadUnknown {
		t.Fatalf("killed process was not marked unknown: %+v", queryState(srvA.URL, cliA))
	}

	// 4 & 6. Two agents on two daemons -> one query shows both; stopping daemon B -> machine-a sees machine-b's agent as unknown.
	writerB := state.NewWriter(state.WriterOptions{
		Machine:           "machine-b",
		StateDir:          t.TempDir(),
		Store:             fc.store(),
		FlushDelay:        80 * time.Millisecond,
		HeartbeatInterval: 300 * time.Millisecond,
	})
	writerB.Record(state.Row{
		AgentID:   "machine-b:777",
		Machine:   "machine-b",
		AgentName: "remote-coder",
		App:       "worker",
		State:     state.Working,
		Step:      "read_file",
	}, 0)
	_ = writerB.FlushNow(ctx)

	// One query on daemon A sees BOTH machine-a and machine-b agents!
	both := queryState(srvA.URL, cliA)
	var sawA, sawB bool
	for _, r := range both {
		if r.Machine == "machine-a" {
			sawA = true
		}
		if r.AgentID == "machine-b:777" && r.State == state.Working {
			sawB = true
		}
	}
	if !sawA || !sawB {
		t.Fatalf("single query did not show both machines: %+v", both)
	}

	// Stop daemon B -> machine-a's reader sees machine-b:777 as unknown!
	_ = writerB.Close()
	afterStop := queryState(srvA.URL, cliA)
	sawRemoteUnknown := false
	for _, r := range afterStop {
		if r.AgentID == "machine-b:777" && r.State == state.Unknown {
			sawRemoteUnknown = true
		}
	}
	if !sawRemoteUnknown {
		t.Fatalf("stopped daemon B agent was not unknown on machine-a: %+v", afterStop)
	}

	// 5. Cut DB while agent works -> no slowdown, afterwards every row is there once and in order.
	fc.down.Store(true)
	t0 := time.Now()
	for _, step := range []string{"model", "read_file", "edit", "bash"} {
		report(srvA.URL, cliA, state.Row{
			AgentID:   "machine-a:outage",
			Machine:   "machine-a",
			AgentName: "outage-agent",
			App:       "terminal",
			State:     state.Working,
			Step:      step,
		}, 0)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("reporting slowed down while DB was away: %v", d)
	}
	fc.down.Store(false)
	_ = writerA.FlushNow(ctx)
	fc.mu.Lock()
	var outageSeqs []uint64
	for _, r := range fc.rows {
		if r.AgentID == "machine-a:outage" {
			outageSeqs = append(outageSeqs, r.Seq)
		}
	}
	fc.mu.Unlock()
	if len(outageSeqs) != 4 || outageSeqs[0] != 1 || outageSeqs[3] != 4 {
		t.Fatalf("outage rows did not recover in order: %v", outageSeqs)
	}

	// 7. Voice reports listen -> think -> idle.
	for _, st := range []struct {
		state state.State
		step  string
	}{
		{state.Working, "listen"},
		{state.Working, "think"},
		{state.Idle, ""},
	} {
		report(srvA.URL, cliA, state.Row{
			AgentID:   "machine-a:voice:99",
			Machine:   "machine-a",
			AgentName: "voice",
			App:       "voice",
			State:     st.state,
			Step:      st.step,
		}, 0)
	}
	_ = writerA.FlushNow(ctx)
	sawVoiceIdle := false
	for _, r := range queryState(srvA.URL, cliA) {
		if r.AgentID == "machine-a:voice:99" && r.App == "voice" && r.State == state.Idle && r.Seq == 3 {
			sawVoiceIdle = true
		}
	}
	if !sawVoiceIdle {
		t.Fatalf("Voice state transitions missing: %+v", queryState(srvA.URL, cliA))
	}
}

// report tells a daemon what the program pid is doing.
func report(daemonURL string, caller *http.Client, row state.Row, pid int) {
	body, _ := json.Marshal(struct {
		state.Row
		PID int `json:"pid,omitempty"`
	}{row, pid})
	if resp, err := caller.Post(daemonURL+home.StatePath, "application/json", bytes.NewReader(body)); err == nil {
		resp.Body.Close()
	}
}
