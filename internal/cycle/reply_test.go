package cycle

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

type funcWorker func(prompt string) (string, error)

func (f funcWorker) PID() int { return 1 }
func (f funcWorker) Step(_ context.Context, prompt string, _ func(string)) (string, error) {
	return f(prompt)
}
func (f funcWorker) Configure(control.ConfigPatch) error { return nil }
func (f funcWorker) Close() error                        { return nil }

func runCycle(t *testing.T, workers map[string]funcWorker) State {
	t.Helper()
	mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		return workers[s.Runner], nil
	})
	defer mgr.Stop(context.Background(), "all")
	eng := NewEngine(mgr, nil, mgr)
	eng.pollDur = time.Millisecond
	if _, err := eng.Start(context.Background(), control.SpawnSpec{InitialPrompt: "g", Runner: "claude",
		Check: &control.Check{Runner: "axon", Rounds: 2}}); err != nil {
		t.Fatal(err)
	}
	for start := time.Now(); time.Since(start) < 3*time.Second; time.Sleep(time.Millisecond) {
		if l := eng.List(); l[0].Status != StatusRunning {
			return l[0]
		}
	}
	t.Fatal("cycle never finished")
	return State{}
}

// The verdict and the fix list count wherever they are in a long answer.
func TestCycleReadsTheWholeVerifierReply(t *testing.T) {
	long := strings.Repeat("I checked another file. ", 40)
	revised := make(chan string, 2)
	st := runCycle(t, map[string]funcWorker{
		"claude": func(p string) (string, error) { revised <- p; return "built", nil },
		"axon": func(p string) (string, error) {
			if strings.Contains(p, "Round 1/") {
				return "VERDICT: REVISE\n" + long + "\n- fix the footer", nil
			}
			return long + "\nVERDICT: PASS", nil
		},
	})
	if st.Status != StatusPassed || len(st.Rounds) != 2 {
		t.Fatalf("status %s after %d rounds, want passed after 2", st.Status, len(st.Rounds))
	}
	<-revised
	if p := <-revised; !strings.Contains(p, "- fix the footer") {
		t.Error("the end of the fix list never reached the builder")
	}
}

// A builder that could not run ends the cycle: there is nothing to verify.
func TestCycleFailsWhenTheBuilderCannotRun(t *testing.T) {
	st := runCycle(t, map[string]funcWorker{
		"claude": func(string) (string, error) { return "", errors.New("claude: login expired") },
		"axon":   func(string) (string, error) { t.Error("verifier ran"); return "VERDICT: PASS", nil },
	})
	if st.Status == StatusPassed || st.Status == StatusNeedsHuman || !strings.Contains(st.LastError, "login expired") {
		t.Fatalf("status %s, error %q", st.Status, st.LastError)
	}
}

// slowDisk takes a while to save, as a busy machine does.
type slowDisk struct {
	mu   sync.Mutex
	last json.RawMessage
}

func (d *slowDisk) SaveCyclesBlob(raw json.RawMessage) {
	time.Sleep(20 * time.Millisecond)
	d.mu.Lock()
	d.last = raw
	d.mu.Unlock()
}
func (d *slowDisk) LoadCyclesBlob() json.RawMessage {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last
}

// Once a Cycle is seen as passed, a restart at that instant keeps it passed.
func TestCycleOutcomeIsSavedBeforeItIsShown(t *testing.T) {
	mgr := control.NewManager("m", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		return funcWorker(func(string) (string, error) { return "VERDICT: PASS", nil }), nil
	})
	defer mgr.Stop(context.Background(), "all")
	disk := &slowDisk{}
	eng := NewEngine(mgr, nil, disk)
	eng.pollDur = time.Millisecond
	if _, err := eng.Start(context.Background(), control.SpawnSpec{InitialPrompt: "g", Runner: "axon",
		Check: &control.Check{Runner: "axon"}}); err != nil {
		t.Fatal(err)
	}
	for start := time.Now(); eng.List()[0].Status == StatusRunning; time.Sleep(time.Millisecond) {
		if time.Since(start) > 3*time.Second {
			t.Fatal("cycle never finished")
		}
	}
	if st := NewEngine(mgr, nil, disk).List()[0]; st.Status != StatusPassed {
		t.Fatalf("after restart: %s (%s)", st.Status, st.Phase)
	}
}

// The user asked for one thing: what each round made is for the checker, and
// the outcome is the only result shown.
func TestOnlyTheOutcomeIsShown(t *testing.T) {
	checks := 0
	mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		if s.Role != RoleVerifier {
			return funcWorker(func(string) (string, error) { return "built", nil }), nil
		}
		return funcWorker(func(string) (string, error) {
			if checks++; checks == 1 {
				return "VERDICT: REVISE", nil
			}
			return "VERDICT: PASS", nil
		}), nil
	})
	defer mgr.Stop(context.Background(), "all")
	mgr.SetProofHook(func(_ context.Context, st control.AgentState, _ control.Turn) *control.WorkCard {
		return &control.WorkCard{Headline: "built it", LiveURL: "http://127.0.0.1:1/"}
	})
	eng := NewEngine(mgr, nil, mgr)
	eng.pollDur = time.Millisecond
	b, err := eng.Start(context.Background(), control.SpawnSpec{InitialPrompt: "g", Name: "shop", Check: &control.Check{}})
	if err != nil {
		t.Fatal(err)
	}
	shown := func() []control.WorkCard { return mgr.MeshOverview(context.Background(), false).Cards }
	eventually(t, "the check passes", func() bool {
		for _, c := range shown() {
			if c.CycleID == "" {
				t.Fatalf("a round was shown: %+v", c)
			}
		}
		return eng.Running() == 0
	})
	if got := shown(); len(got) != 1 || got[0].Status != control.CardOpen || got[0].LiveURL == "" {
		t.Fatalf("shown %+v", got)
	}
	// What the user asks of the same agent afterwards is theirs to see.
	if _, err := mgr.Send(context.Background(), b.ID, control.SendRequest{Prompt: "darker"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the next result is shown", func() bool { return len(shown()) == 2 })
}

// A real checker dresses its verdict up, or forgets it. Neither may send the
// builder back to work that is right.
func TestAVerdictIsReadHoweverItIsWritten(t *testing.T) {
	for reply, want := range map[string][2]bool{
		"VERDICT: PASS":                            {true, true},
		"All good.\n\n**Verdict:** pass":           {true, true},
		"## Verdict\n\nPASSED":                     {true, true},
		"**VERDICT: REVISE**\n- fix it":            {false, true},
		"Verdict: fail. After that: VERDICT: PASS": {false, true},
		"It looks fine to me.":                     {false, false},
		"The verdict is hard to give":              {false, false},
	} {
		if pass, clear := readVerdict(reply); pass != want[0] || clear != want[1] {
			t.Errorf("%q reads as pass=%v clear=%v", reply, pass, clear)
		}
	}

	for second, want := range map[string]Status{"VERDICT: PASS": StatusPassed, "Hard to say.": StatusError} {
		built, asked := 0, 0
		st := runCycle(t, map[string]funcWorker{
			"claude": func(string) (string, error) { built++; return "built", nil },
			"axon": func(string) (string, error) {
				if asked++; asked == 1 {
					return "I looked at everything.", nil
				}
				return second, nil
			},
		})
		if st.Status != want || built != 1 || asked != 2 {
			t.Errorf("after %q: %s, built %d times, asked %d times", second, st.Status, built, asked)
		}
	}
}

// ctxWorker is a funcWorker that can be broken off.
type ctxWorker func(ctx context.Context, prompt string) (string, error)

func (f ctxWorker) PID() int { return 1 }
func (f ctxWorker) Step(ctx context.Context, prompt string, _ func(string)) (string, error) {
	return f(ctx, prompt)
}
func (f ctxWorker) Configure(control.ConfigPatch) error { return nil }
func (f ctxWorker) Close() error                        { return nil }
