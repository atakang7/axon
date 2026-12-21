package cycle

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

type funcWorker func(prompt string) (string, error)

func (f funcWorker) PID() int { return 1 }
func (f funcWorker) Step(_ context.Context, prompt string, _ func(string)) (string, error) {
	return f(prompt)
}
func (f funcWorker) Interrupt() bool                     { return true }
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
	if _, err := eng.Start(context.Background(), Spec{Goal: "g", MaxRounds: 2,
		Builder: StageRunner{Runner: "claude"}, Verifier: StageRunner{Runner: "axon"}}); err != nil {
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
