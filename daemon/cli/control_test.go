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
	var got control.AgentState
	for end := time.Now().Add(5 * time.Second); got.LastReply == "" && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		got, _ = cli.Get(ctx, st.ID)
	}
	if got.LastReply != "Built it." {
		t.Fatalf("agent = %+v", got)
	}

	// A restarted daemon still has the agent, and can steer/configure it before it is awake.
	again := startEnvServer(t, stateDir)
	if list, _ := again.List(ctx); len(list) != 1 || list[0].LastReply != "Built it." {
		t.Errorf("after restart: agents = %+v", list)
	}
	if err := again.Interrupt(ctx, st.ID); err != nil {
		t.Errorf("interrupt a sleeping agent: %v", err)
	}
	model := "x/y"
	if got, err := again.Configure(ctx, st.ID, control.ConfigPatch{Model: &model}); err != nil || got.Model != model {
		t.Errorf("configure a sleeping agent: %+v %v", got, err)
	}
}
