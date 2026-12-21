package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/cycle"
	"github.com/atakang7/axon/v2/internal/fleet"
)

// envCycleWorker builds by editing a file and verifies only with proof of it.
type envCycleWorker struct {
	spec control.SpawnSpec
	seen chan string
}

func (w *envCycleWorker) PID() int { return 1 }
func (w *envCycleWorker) Step(_ context.Context, prompt string, _ func(string)) (string, error) {
	if w.spec.Role != cycle.RoleVerifier {
		f, err := os.OpenFile(filepath.Join(w.spec.Cwd, "app.txt"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return "", err
		}
		defer f.Close()
		_, err = f.WriteString("built\n")
		return "Built it.", err
	}
	w.seen <- prompt
	if strings.Contains(prompt, "Round 1/") {
		return "VERDICT: REVISE\n- again", nil
	}
	return "VERDICT: PASS", nil
}
func (w *envCycleWorker) Interrupt() bool                     { return false }
func (w *envCycleWorker) Configure(control.ConfigPatch) error { return nil }
func (w *envCycleWorker) Close() error                        { return nil }

func startEnvServer(t *testing.T, stateDir string, workers control.WorkerFactory) *httptest.Server {
	t.Helper()
	opts := envFlags{name: "here", folder: t.TempDir()}
	mgr, cycles := newEnvControl(opts, workers, stateDir)
	srv := httptest.NewServer((&axon.EnvDaemon{Name: opts.name, Folder: opts.folder, Control: mgr, Cycles: cycles}).Handler())
	t.Cleanup(func() { srv.Close(); _ = mgr.Stop(context.Background(), "all") })
	return srv
}

func listCycles(t *testing.T, url string) []cycle.State {
	t.Helper()
	resp, err := http.Get(url + "/v1/cycles")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []cycle.State
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("GET /v1/cycles: HTTP %d: %v", resp.StatusCode, err)
	}
	return out
}

func startCycle(t *testing.T, url string, spec cycle.Spec) cycle.State {
	t.Helper()
	raw, _ := json.Marshal(spec)
	resp, err := http.Post(url+"/v1/cycles", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/cycles: HTTP %d", resp.StatusCode)
	}
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if got := listCycles(t, url); got[0].Status != cycle.StatusRunning {
			return got[0]
		}
	}
	t.Fatalf("cycle still running: %+v", listCycles(t, url))
	return cycle.State{}
}

func TestEnvServesCyclesWithProofAndKeepsThem(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	repo, stateDir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("start\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "start"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	seen := make(chan string, 4)
	workers := func(_ context.Context, spec control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		return &envCycleWorker{spec: spec, seen: seen}, nil
	}
	srv := startEnvServer(t, stateDir, workers)
	got := startCycle(t, srv.URL, cycle.Spec{Goal: "build it", Cwd: repo})
	if got.Status != cycle.StatusPassed || len(got.Rounds) != 2 {
		t.Fatalf("cycle = %+v", got)
	}
	// Each round must show the verifier that round's own diff.
	for i, want := range []string{"app.txt | 1 +", "app.txt | 2 ++"} {
		if p := <-seen; !strings.Contains(p, want) {
			t.Errorf("round %d: verifier did not get %q:\n%s", i+1, want, p)
		}
	}

	// A restarted daemon still has the cycle and its builder, and can be
	// steered before that builder is awake.
	again := startEnvServer(t, stateDir, workers)
	if l := listCycles(t, again.URL); len(l) != 1 || l[0].Status != cycle.StatusPassed {
		t.Fatalf("after restart: %+v", l)
	}
	cli := &control.HTTPClient{BaseURL: again.URL}
	if err := cli.Interrupt(context.Background(), got.BuilderAgentID); err != nil {
		t.Errorf("interrupt a sleeping agent: %v", err)
	}
	model := "x/y"
	if st, err := cli.Configure(context.Background(), got.BuilderAgentID, control.ConfigPatch{Model: &model}); err != nil || st.Model != model {
		t.Errorf("configure a sleeping agent: %+v %v", st, err)
	}
}

func TestEnvCycleOnUnknownMachineFailsInsteadOfRunningHere(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	srv := startEnvServer(t, "", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		t.Error("spawned a worker here")
		return nil, os.ErrInvalid
	})
	got := startCycle(t, srv.URL, cycle.Spec{Goal: "x", Builder: cycle.StageRunner{Machine: "nowhere"}})
	if got.Status != cycle.StatusError || !strings.Contains(got.LastError, "nowhere") {
		t.Fatalf("cycle = %+v", got)
	}
}

func TestVoiceReachesEnvCycles(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	srv := startEnvServer(t, "", nil)
	c := &fleet.Coordinator{Local: &control.HTTPClient{BaseURL: srv.URL}}
	if out, _ := c.Execute(context.Background(), "fleet_cycles", `{"action":"list"}`); strings.TrimSpace(out) != "[]" {
		t.Errorf("list = %q", out)
	}
	if out, _ := c.Execute(context.Background(), "fleet_cycles", `{"action":"stop","cycle_id":"cycle-9"}`); !strings.Contains(out, "not found") {
		t.Errorf("stopping an unknown cycle = %q", out)
	}
}
