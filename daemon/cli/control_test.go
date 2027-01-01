package cli

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/daemon"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/trust"
)

type envWorker struct{}

func (envWorker) PID() int { return 1 }
func (envWorker) Step(context.Context, string, func(string)) (string, error) {
	return "Built it.", nil
}
func (envWorker) Interrupt() bool                  { return false }
func (envWorker) Configure(home.ConfigPatch) error { return nil }
func (envWorker) Close() error                     { return nil }

func startEnvServer(t *testing.T, stateDir string) *home.FleetClient {
	t.Helper()
	opts := envFlags{name: "here", folder: t.TempDir()}
	keys, err := trust.Open(t.TempDir(), opts.name)
	if err != nil {
		t.Fatal(err)
	}
	mgr := newEnvControl(opts, keys, func(context.Context, home.SpawnSpec, string) (control.WorkerHandle, error) {
		return envWorker{}, nil
	}, stateDir)
	srv := httptest.NewUnstartedServer((&daemon.Daemon{Name: opts.name, Keys: keys, Folder: opts.folder, Control: mgr}).Handler())
	srv.TLS = keys.ServerTLS()
	srv.StartTLS()
	t.Cleanup(func() { srv.Close(); _ = mgr.Stop(context.Background(), "all") })
	return &home.FleetClient{BaseURL: srv.URL, HTTP: keys.Client(10 * time.Second)}
}

func TestEnvKeepsAgentsAndTheirResultsAcrossARestart(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	ctx, stateDir := context.Background(), t.TempDir()
	cli := startEnvServer(t, stateDir)
	st, err := cli.Spawn(ctx, home.SpawnSpec{Name: "builder", Cwd: t.TempDir(), InitialPrompt: "build it"})
	if err != nil {
		t.Fatal(err)
	}
	var got home.AgentState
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
	if got, err := again.Configure(ctx, st.ID, home.ConfigPatch{Model: &model}); err != nil || got.Model != model {
		t.Errorf("configure a sleeping agent: %+v %v", got, err)
	}
}
