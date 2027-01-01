package control

import (
	"context"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
)

// lateWorker has nothing to interrupt yet, like a runner still starting its
// process: only the turn's context can stop it.
type lateWorker struct{ steps chan string }

func (w *lateWorker) PID() int                         { return 1 }
func (w *lateWorker) Interrupt() bool                  { return false }
func (w *lateWorker) Configure(home.ConfigPatch) error { return nil }
func (w *lateWorker) Close() error                     { return nil }
func (w *lateWorker) Step(ctx context.Context, prompt string, _ func(string)) (string, error) {
	w.steps <- prompt
	if prompt == "first" {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return "ok", nil
}

func TestSteerStopsATurnThatHasOnlyJustBegun(t *testing.T) {
	ctx := context.Background()
	w := &lateWorker{steps: make(chan string, 2)}
	m := NewManager("here", func(context.Context, home.SpawnSpec, string) (WorkerHandle, error) { return w, nil })
	defer func() { _ = m.Stop(ctx, "all") }()
	st, err := m.Spawn(ctx, home.SpawnSpec{Name: "a", Cwd: t.TempDir(), InitialPrompt: "first"})
	if err != nil {
		t.Fatal(err)
	}
	<-w.steps
	if _, err := m.Send(ctx, st.ID, home.SendRequest{Prompt: "second", Mode: home.ModeSteer}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-w.steps:
		if got != "second" {
			t.Fatalf("ran %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the first turn was never stopped")
	}
}
