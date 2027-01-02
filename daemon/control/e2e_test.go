package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/daemon/internal/netx"
)

// fakeWorker simulates a real multi-step Axon agent executing slow tools,
// honoring Interrupt(), Configure(), and Close() deterministically.
type fakeWorker struct {
	pid         int
	sessionID   string
	mu          sync.Mutex
	cfg         home.SpawnSpec
	stepCancel  context.CancelFunc
	closed      atomic.Bool
	stepCount   atomic.Int32
	toolsRun    []string
	promptsSeen []string
	stepDelay   time.Duration
	failOn      string
}

func (f *fakeWorker) PID() int { return f.pid }

func (f *fakeWorker) Step(ctx context.Context, prompt string, onTool func(name string)) (string, error) {
	if f.failOn != "" && strings.Contains(prompt, f.failOn) {
		return "", errors.New("simulated tool/model failure")
	}
	sctx, cancel := context.WithCancel(ctx)
	f.mu.Lock()
	f.stepCancel = cancel
	f.promptsSeen = append(f.promptsSeen, prompt)
	noReason := f.cfg.NoReasoning
	mode := f.cfg.Mode
	model := f.cfg.Model
	f.mu.Unlock()
	defer cancel()

	// Simulate multi-step tool loop (read_file -> bash -> write_file).
	tools := []string{"read_file", "bash", "write_file"}
	delay := f.stepDelay
	if delay <= 0 {
		delay = 15 * time.Millisecond
	}
	for _, tn := range tools {
		if onTool != nil {
			onTool(tn)
		}
		select {
		case <-sctx.Done():
			return "", context.Canceled
		case <-time.After(delay):
		}
		f.mu.Lock()
		f.toolsRun = append(f.toolsRun, tn)
		f.mu.Unlock()
		if onTool != nil {
			onTool("")
		}
	}
	n := f.stepCount.Add(1)
	return fmt.Sprintf("done#%d session=%s no_reasoning=%v mode=%s model=%s prompt=%s", n, f.sessionID, noReason, mode, model, prompt), nil
}

func (f *fakeWorker) Interrupt() bool {
	f.mu.Lock()
	c := f.stepCancel
	f.mu.Unlock()
	if c != nil {
		c()
		return true
	}
	return false
}

func (f *fakeWorker) Configure(patch home.ConfigPatch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if patch.Model != nil {
		f.cfg.Model = *patch.Model
	}
	if patch.Mode != nil {
		f.cfg.Mode = *patch.Mode
	}
	if patch.NoReasoning != nil {
		f.cfg.NoReasoning = *patch.NoReasoning
	}
	if patch.ContextLimit != nil {
		f.cfg.ContextLimit = *patch.ContextLimit
	}
	return nil
}

func (f *fakeWorker) Close() error {
	f.closed.Store(true)
	f.Interrupt()
	return nil
}

func waitForEvent(t *testing.T, ch <-chan home.FleetEvent, pred func(home.FleetEvent) bool, timeout time.Duration) home.FleetEvent {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("event channel closed unexpectedly")
			}
			if pred(ev) {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out after %v waiting for event", timeout)
		}
	}
}

func TestE2E_MultiWorkerSameDirIsolation(t *testing.T) {
	dir := t.TempDir()
	var pidSeq atomic.Int32
	mgr := NewManager("zperson", func(_ context.Context, spec home.SpawnSpec, sessionID string) (WorkerHandle, error) {
		return &fakeWorker{pid: int(1000 + pidSeq.Add(1)), sessionID: sessionID, cfg: spec}, nil
	})
	defer mgr.Stop(context.Background(), "all")

	ctx := context.Background()
	a, err := mgr.Spawn(ctx, home.SpawnSpec{Cwd: dir, Model: "default", Fresh: true, InitialPrompt: "task A"})
	if err != nil {
		t.Fatalf("spawn A: %v", err)
	}
	b, err := mgr.Spawn(ctx, home.SpawnSpec{Cwd: dir, Model: "auto", Fresh: true, InitialPrompt: "task B"})
	if err != nil {
		t.Fatalf("spawn B: %v", err)
	}
	if a.ID == b.ID || a.SessionID == b.SessionID {
		t.Fatalf("collision: A=(%s,%s) B=(%s,%s)", a.ID, a.SessionID, b.ID, b.SessionID)
	}
	if a.Model != "" || b.Model != "" {
		t.Fatalf("placeholder model not normalized: a=%q b=%q", a.Model, b.Model)
	}
	list, err := mgr.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("List = (%d, %v), want 2", len(list), err)
	}
}

func TestE2E_LongTaskMidFlightSteerAndQueue(t *testing.T) {
	var created *fakeWorker
	mgr := NewManager("zperson", func(_ context.Context, spec home.SpawnSpec, sessionID string) (WorkerHandle, error) {
		created = &fakeWorker{pid: 2001, sessionID: sessionID, cfg: spec, stepDelay: 120 * time.Millisecond}
		return created, nil
	})
	defer mgr.Stop(context.Background(), "all")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := mgr.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}

	st, err := mgr.Spawn(ctx, home.SpawnSpec{Name: "builder", InitialPrompt: "slow original task"})
	if err != nil {
		t.Fatal(err)
	}
	// Wait until first tool starts on the slow original task.
	waitForEvent(t, events, func(e home.FleetEvent) bool { return e.Kind == home.EventToolStarted && e.AgentID == st.ID }, 2*time.Second)

	// Mid-flight STEER interrupts the slow task immediately and pivots.
	res, err := mgr.Send(ctx, st.ID, home.SendRequest{Prompt: "urgent steered task", Mode: home.ModeSteer})
	if err != nil || !res.Interrupted {
		t.Fatalf("steer Send = (%+v, %v), want Interrupted=true", res, err)
	}

	// Queue a follow-up while the steered task is running.
	qres, err := mgr.Send(ctx, st.ID, home.SendRequest{Prompt: "queued follow-up", Mode: home.ModeQueue})
	if err != nil || qres.Interrupted || qres.QueueDepth < 1 {
		t.Fatalf("queue Send = (%+v, %v)", qres, err)
	}

	// Expect turn_done for steered task, then turn_done for queued follow-up.
	ev1 := waitForEvent(t, events, func(e home.FleetEvent) bool {
		return e.Kind == home.EventTurnDone && strings.Contains(e.Summary, "urgent steered task")
	}, 3*time.Second)
	ev2 := waitForEvent(t, events, func(e home.FleetEvent) bool {
		return e.Kind == home.EventTurnDone && strings.Contains(e.Summary, "queued follow-up")
	}, 3*time.Second)
	if !strings.Contains(ev1.Summary, "urgent steered task") || !strings.Contains(ev2.Summary, "queued follow-up") {
		t.Fatalf("unexpected summaries: %q / %q", ev1.Summary, ev2.Summary)
	}
}

func TestE2E_LiveMidSessionReconfigureAndAtomicStop(t *testing.T) {
	var workers []*fakeWorker
	var mu sync.Mutex
	mgr := NewManager("zperson", func(_ context.Context, spec home.SpawnSpec, sessionID string) (WorkerHandle, error) {
		w := &fakeWorker{pid: 3000 + len(workers), sessionID: sessionID, cfg: spec, stepDelay: 10 * time.Millisecond}
		mu.Lock()
		workers = append(workers, w)
		mu.Unlock()
		return w, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, _ := mgr.Subscribe(ctx)

	st, err := mgr.Spawn(ctx, home.SpawnSpec{Name: "coder", NoReasoning: false, Mode: "default"})
	if err != nil {
		t.Fatal(err)
	}

	// Live reconfigure mid-session without restarting the worker.
	noR := true
	agile := "agile"
	mod := "deepseek/deepseek-v4.1-flash-1214"
	updated, err := mgr.Configure(ctx, st.ID, home.ConfigPatch{NoReasoning: &noR, Mode: &agile, Model: &mod})
	if err != nil || !updated.NoReasoning || updated.Mode != "agile" || updated.Model != mod {
		t.Fatalf("Configure = (%+v, %v)", updated, err)
	}

	// Next turn must reflect the live config.
	if _, err := mgr.Send(ctx, st.ID, home.SendRequest{Prompt: "check config"}); err != nil {
		t.Fatal(err)
	}
	ev := waitForEvent(t, events, func(e home.FleetEvent) bool { return e.Kind == home.EventTurnDone }, 2*time.Second)
	if !strings.Contains(ev.Summary, "no_reasoning=true mode=agile model=deepseek/deepseek-v4.1-flash-1214") {
		t.Fatalf("live config not applied: %q", ev.Summary)
	}

	// Atomic Stop("all") closes handles and clears List() immediately.
	if err := mgr.Stop(ctx, "all"); err != nil {
		t.Fatal(err)
	}
	list, _ := mgr.List(ctx)
	if len(list) != 0 {
		t.Fatalf("List after Stop(all) = %d, want 0", len(list))
	}
	if !workers[0].closed.Load() {
		t.Fatal("worker handle was not closed on Stop")
	}
}

type handlerTransport struct{ h http.Handler }

func (ht handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	ht.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

func TestE2E_HTTPClientAndConcurrentChaos(t *testing.T) {
	var pidSeq atomic.Int32
	mgr := NewManager("zperson", func(_ context.Context, spec home.SpawnSpec, sessionID string) (WorkerHandle, error) {
		return &fakeWorker{pid: int(4000 + pidSeq.Add(1)), sessionID: sessionID, cfg: spec, stepDelay: 15 * time.Millisecond}, nil
	})
	defer mgr.Stop(context.Background(), "all")

	client := &home.FleetClient{
		BaseURL: "http://control.local",
		HTTP:    netx.NewClient(netx.Options{Transport: handlerTransport{Handler(mgr)}}),
	}

	ctx := context.Background()
	var wg sync.WaitGroup
	// Spawn 3 concurrent workers and hammer them with steers, queues, reconfigs, and list polls.
	for i := range 3 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			st, err := client.Spawn(ctx, home.SpawnSpec{
				Name:          fmt.Sprintf("chaos-%d", idx),
				InitialPrompt: fmt.Sprintf("init-%d", idx),
			})
			if err != nil {
				t.Errorf("spawn %d: %v", idx, err)
				return
			}
			_, _ = client.Send(ctx, st.ID, home.SendRequest{Prompt: "steer-1", Mode: home.ModeSteer})
			_, _ = client.Send(ctx, st.ID, home.SendRequest{Prompt: "queue-2", Mode: home.ModeQueue})
			tr := true
			_, _ = client.Configure(ctx, st.ID, home.ConfigPatch{NoReasoning: &tr})
			_, _ = client.List(ctx)
			_ = client.Interrupt(ctx, st.ID)
		}(i)
	}
	wg.Wait()

	if err := client.Stop(ctx, "all"); err != nil {
		t.Fatalf("HTTP Stop(all): %v", err)
	}
	list, err := client.List(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("HTTP List after Stop(all) = (%d, %v), want 0", len(list), err)
	}
}
