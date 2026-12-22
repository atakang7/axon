package cycle

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

type cycleScriptWorker struct {
	runner string
	round  *atomic.Int32
	mu     sync.Mutex
	seen   []string
}

func (w *cycleScriptWorker) PID() int { return 6100 }

func (w *cycleScriptWorker) Step(_ context.Context, prompt string, _ func(string)) (string, error) {
	w.mu.Lock()
	w.seen = append(w.seen, prompt)
	w.mu.Unlock()

	if w.runner == "claude" {
		r := w.round.Add(1)
		if r == 1 {
			return "Built v1 auth form (missing mobile padding).", nil
		}
		return "Fixed mobile padding and contrast in v2 auth form.", nil
	}
	// Verifier ("axon"): Round 1 rejects with REVISE, Round 2 approves with PASS!
	if strings.Contains(prompt, "Round 1/") {
		return "VERDICT: REVISE\n- Mobile viewport 390x844 clips submit button; add 16px padding.", nil
	}
	return "VERDICT: PASS — Desktop and mobile layouts both clean and functional.", nil
}

func (w *cycleScriptWorker) Interrupt() bool                     { return true }
func (w *cycleScriptWorker) Configure(control.ConfigPatch) error { return nil }
func (w *cycleScriptWorker) Close() error                        { return nil }

func TestE2E_MultiRunnerCycleReviseThenPass(t *testing.T) {
	var builderTurn atomic.Int32
	var builderWorker *cycleScriptWorker

	mgr := control.NewManager("zperson", func(_ context.Context, spec control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		w := &cycleScriptWorker{runner: spec.Runner, round: &builderTurn}
		if spec.Runner == "claude" {
			builderWorker = w
		}
		return w, nil
	})
	defer mgr.Stop(context.Background(), "all")

	// Attach a simulated ProofHook so every Builder round produces a WorkCard with LiveURL + DiffStat.
	mgr.SetProofHook(func(_ context.Context, ag control.AgentState, turn control.Turn) *control.WorkCard {
		reply := turn.Reply
		if !strings.Contains(ag.Name, "builder") {
			return nil
		}
		return &control.WorkCard{
			Kind:     control.CardReview,
			Headline: "Draft build",
			Summary:  reply,
			LiveURL:  "http://127.0.0.1:3000",
			DiffStat: " src/Auth.tsx | 42 ++++++++++",
		}
	})

	eng := NewEngine(mgr, nil, mgr)
	eng.pollDur = 10 * time.Millisecond

	st, err := eng.Start(context.Background(), Spec{
		Name:      "Auth Page Polish",
		Project:   "standard-ui",
		Goal:      "Build responsive login page with mobile padding",
		Builder:   StageRunner{Runner: "claude"},
		Verifier:  StageRunner{Runner: "axon"},
		MaxRounds: 3,
	})
	if err != nil || st.ID == "" {
		t.Fatalf("Start cycle: st=%+v err=%v", st, err)
	}

	// Wait for cycle to complete Round 1 (REVISE) -> Round 2 (PASS)!
	deadline := time.Now().Add(4 * time.Second)
	var final State
	for time.Now().Before(deadline) {
		list := eng.List()
		if len(list) == 1 && list[0].Status != StatusRunning {
			final = list[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if final.Status != StatusPassed {
		t.Fatalf("Cycle status = %q (err=%q), want %q; state=%+v", final.Status, final.LastError, StatusPassed, final)
	}
	if len(final.Rounds) != 2 || final.Rounds[0].VerifierVerdict != "REVISE" || final.Rounds[1].VerifierVerdict != "PASS" {
		t.Fatalf("unexpected cycle rounds: %+v", final.Rounds)
	}
	if final.FinalCardID == "" {
		t.Fatal("expected FinalCardID on passed cycle")
	}

	// Builder ("claude") must have received Verifier's mobile padding critique in Round 2!
	builderWorker.mu.Lock()
	prompts := append([]string(nil), builderWorker.seen...)
	builderWorker.mu.Unlock()
	if len(prompts) != 2 || !strings.Contains(prompts[1], "390x844 clips submit button") {
		t.Fatalf("builder did not receive verifier critique in round 2: %+v", prompts)
	}
}
