package control

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/state"
)

// teamWorker answers each prompt with do.
type teamWorker struct {
	id string
	do func(ctx context.Context, id, prompt string) (string, error)

	mu   sync.Mutex
	stop context.CancelFunc
}

func (w *teamWorker) PID() int { return 1 }
func (w *teamWorker) Step(ctx context.Context, prompt string, _ func(string)) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w.mu.Lock()
	w.stop = cancel
	w.mu.Unlock()
	out, err := w.do(ctx, w.id, prompt)
	if ctx.Err() != nil {
		return "", context.Canceled
	}
	return out, err
}
func (w *teamWorker) Interrupt() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stop != nil {
		w.stop()
	}
	return true
}
func (w *teamWorker) Configure(ConfigPatch) error { return nil }
func (w *teamWorker) Close() error                { return nil }

type heard struct {
	mu  sync.Mutex
	all map[string][]string
}

func (h *heard) by(id string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.all[id]...)
}

// teamOf is a machine whose agents do what their prompt says: "slow" works
// until it is stopped, "wait N" takes that long, "fail" fails.
func teamOf(name string, h *heard) *Manager {
	do := func(ctx context.Context, id, prompt string) (string, error) {
		h.mu.Lock()
		if h.all == nil {
			h.all = map[string][]string{}
		}
		h.all[id] = append(h.all[id], prompt)
		h.mu.Unlock()
		if strings.HasPrefix(prompt, "slow") {
			<-ctx.Done()
			return "", ctx.Err()
		}
		if d, err := time.ParseDuration(strings.TrimPrefix(prompt, "wait ")); err == nil {
			time.Sleep(d)
		}
		if prompt == "fail" {
			return "", errors.New("no such model")
		}
		return "did: " + strings.ReplaceAll(prompt, "\n", " / "), nil
	}
	return NewManager(name, func(_ context.Context, spec SpawnSpec, _ string) (WorkerHandle, error) {
		return &teamWorker{id: spec.ID, do: do}, nil
	})
}

func start(t *testing.T, m *Manager, name, prompt string, by ...string) AgentState {
	t.Helper()
	st, err := m.Spawn(context.Background(), SpawnSpec{Name: name, InitialPrompt: prompt, StartedBy: by})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

func TestReportsGoToWhoeverStartedTheAgent(t *testing.T) {
	h := &heard{}
	m := teamOf("lab", h)
	top := start(t, m, "top", "")
	lead := start(t, m, "lead", "", top.ID)
	start(t, m, "quick", "wait 30ms", top.ID, lead.ID)
	start(t, m, "late", "wait 400ms", top.ID, lead.ID)
	start(t, m, "bad", "fail", top.ID, lead.ID)

	until(t, "lead hears all three", func() bool { return len(h.by(lead.ID)) == 3 })
	all := strings.Join(h.by(lead.ID), "\n")
	for _, want := range []string{"[Report from quick (lab:w3), which you started]\ndid: wait 30ms", "did: wait 400ms", "It failed: no such model"} {
		if !strings.Contains(all, want) {
			t.Errorf("lead did not hear %q in\n%s", want, all)
		}
	}
	until(t, "top hears", func() bool { return len(h.by(top.ID)) > 0 })
	time.Sleep(100 * time.Millisecond)
	// Lead was not done while late still worked, so it reported once.
	if got := h.by(top.ID); len(got) != 1 || !strings.Contains(got[0], "Report from lead") {
		t.Fatalf("top heard %q", got)
	}
}

func TestReportGoesUpWhenTheStarterIsGone(t *testing.T) {
	h := &heard{}
	m := teamOf("lab", h)
	top := start(t, m, "top", "")
	st := AgentState{ID: "lab:w9", Name: "orphan", StartedBy: []string{top.ID, "lab:w8"}}
	if !m.passUp(context.Background(), st, "done", 0) {
		t.Fatal("not delivered")
	}
	until(t, "top hears", func() bool { return len(h.by(top.ID)) == 1 })
	if got := h.by(top.ID)[0]; !strings.Contains(got, "is gone, so it comes to you") {
		t.Fatal(got)
	}
	st.StartedBy = []string{"lab:w8"}
	m.passUp(context.Background(), st, "done", 0)
	cards, _ := m.ListCards(context.Background(), true)
	if len(cards) != 1 || cards[0].Helper || cards[0].Summary != "done" {
		t.Fatalf("the user got %+v", cards)
	}
}

func TestTeamLimits(t *testing.T) {
	m := teamOf("lab", &heard{})
	top := start(t, m, "top", "")
	ctx := context.Background()
	if _, err := m.Spawn(ctx, SpawnSpec{StartedBy: []string{top.ID, "a", "b", top.ID}}); !errors.Is(err, ErrLimit) {
		t.Fatalf("too deep: %v", err)
	}
	if _, err := m.Spawn(ctx, SpawnSpec{StartedBy: []string{"lab:w77"}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("starter gone: %v", err)
	}
	// All ask at the same moment, as a model that calls tools in parallel does.
	var wg sync.WaitGroup
	errs := make(chan error, MaxAtOnce+4)
	for range MaxAtOnce + 4 {
		wg.Go(func() {
			_, err := m.Spawn(ctx, SpawnSpec{InitialPrompt: "slow", StartedBy: []string{top.ID}})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	refused := 0
	for err := range errs {
		if errors.Is(err, ErrLimit) {
			refused++
		}
	}
	if refused != 4 {
		t.Fatalf("refused %d", refused)
	}
	start(t, m, "the user's own", "slow") // the user is not limited
	if err := m.Stop(ctx, top.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := m.List(ctx); len(left) != 1 {
		t.Fatalf("left after stopping top: %d", len(left))
	}
}

func TestATeamOverTwoMachines(t *testing.T) {
	h := &heard{}
	lab, pc := teamOf("lab", h), teamOf("pc", h)
	ls, ps := httptest.NewServer(Handler(lab)), httptest.NewServer(Handler(pc))
	defer ls.Close()
	peers := func(self, other, url string) func(context.Context) []PeerNode {
		return func(context.Context) []PeerNode {
			return []PeerNode{{Name: self, Local: true}, {Name: other, BaseURL: url}}
		}
	}
	lab.SetPeerDiscovery(peers("lab", "pc", ps.URL))
	pc.SetPeerDiscovery(peers("pc", "lab", ls.URL))
	ctx := context.Background()

	top := start(t, lab, "top", "")
	far := &HTTPClient{BaseURL: ps.URL}
	if _, err := far.Spawn(ctx, SpawnSpec{Name: "far", InitialPrompt: "wait 20ms", StartedBy: []string{top.ID}}); err != nil {
		t.Fatal(err)
	}
	until(t, "the report crosses", func() bool { return len(h.by(top.ID)) == 1 })
	if _, err := far.Spawn(ctx, SpawnSpec{Name: "far2", InitialPrompt: "slow", StartedBy: []string{top.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := lab.Stop(ctx, "top"); err != nil {
		t.Fatal(err)
	}
	if left, _ := pc.List(ctx); len(left) != 0 {
		t.Fatalf("still on pc: %+v", left)
	}

	// Its agents do not vanish with the machine.
	start(t, pc, "kept", "")
	if all, _ := lab.House(ctx); len(all) != 1 {
		t.Fatalf("house: %+v", all)
	}
	ps.Close()
	if all, _ := lab.House(ctx); len(all) != 1 || all[0].Status != StatusOffline || all[0].Name != "kept" {
		t.Fatalf("house without pc: %+v", all)
	}
}

func TestARestartReportsWhatItCutOff(t *testing.T) {
	dir := t.TempDir()
	open := func(h *heard) *Manager {
		st, err := state.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		m := teamOf("lab", h)
		if err := m.EnablePersistence(st); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := open(&heard{})
	top := start(t, m, "top", "")
	start(t, m, "ended", "wait 1ms", top.ID)
	until(t, "all idle", func() bool {
		all, _ := m.List(context.Background())
		for _, a := range all {
			if busy(a.Status) {
				return false
			}
		}
		return all[0].Turn == 1
	})
	start(t, m, "cut", "slow", top.ID)

	h := &heard{}
	m = open(h) // the first one is gone without a word, like after a crash
	m.ReportLost(context.Background())
	until(t, "top hears", func() bool { return len(h.by(top.ID)) > 0 })
	if got := h.by(top.ID); len(got) != 1 || !strings.Contains(got[0], "Report from cut") || !strings.Contains(got[0], "restarted") {
		t.Fatalf("heard %q", got)
	}
}
