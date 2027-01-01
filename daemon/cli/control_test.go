package cli

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/daemon"
	"github.com/atakang7/axon/v2/daemon/control"
)

type envWorker struct{}

func (envWorker) PID() int { return 1 }
func (envWorker) Step(context.Context, string, func(string)) (string, error) {
	return "Built it.", nil
}
func (envWorker) Interrupt() bool                     { return false }
func (envWorker) Configure(control.ConfigPatch) error { return nil }
func (envWorker) Close() error                        { return nil }

func startEnvServer(t *testing.T, stateDir string) *control.HTTPClient {
	t.Helper()
	opts := envFlags{name: "here", folder: t.TempDir()}
	mgr := newEnvControl(opts, func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		return envWorker{}, nil
	}, stateDir)
	srv := httptest.NewServer((&daemon.Daemon{Name: opts.name, Folder: opts.folder, Control: mgr}).Handler())
	t.Cleanup(func() { srv.Close(); _ = mgr.Stop(context.Background(), "all") })
	return &control.HTTPClient{BaseURL: srv.URL}
}

func TestEnvKeepsAgentsAndTheirResultsAcrossARestart(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	ctx, stateDir := context.Background(), t.TempDir()
	cli := startEnvServer(t, stateDir)
	st, err := cli.Spawn(ctx, control.SpawnSpec{Name: "builder", Cwd: t.TempDir(), InitialPrompt: "build it"})
	if err != nil {
		t.Fatal(err)
	}
	var cards []control.WorkCard
	for end := time.Now().Add(5 * time.Second); len(cards) == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		cards, _ = cli.ListCards(ctx, true)
	}
	if len(cards) != 1 || cards[0].Headline != "Built it." {
		t.Fatalf("cards = %+v", cards)
	}

	// A restarted daemon still has both, and can steer the agent before it is awake.
	again := startEnvServer(t, stateDir)
	if cards, _ := again.ListCards(ctx, true); len(cards) != 1 {
		t.Errorf("after restart: cards = %+v", cards)
	}
	if err := again.Interrupt(ctx, st.ID); err != nil {
		t.Errorf("interrupt a sleeping agent: %v", err)
	}
	model := "x/y"
	if got, err := again.Configure(ctx, st.ID, control.ConfigPatch{Model: &model}); err != nil || got.Model != model {
		t.Errorf("configure a sleeping agent: %+v %v", got, err)
	}
}
