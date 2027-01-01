package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/node"
)

// Two computers: each daemon exposes /v1/acp and a client targeting either
// machine spawns, drives, and inspects agents over ACP.
func TestTwoDaemonsWorkAsOne(t *testing.T) {
	e := hosttest.New(t)
	e.LLM.Script(func(_ int, _ map[string]any) []string {
		return []string{hosttest.TextChunk("Shop ready on far"), hosttest.UsageChunk(5, 5)}
	})
	e.WriteFile(t, e.UserDir+"/.env", "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	t.Setenv("AXON_OPENROUTER_URL", e.LLM.Srv.URL)

	far := startAxonEnvAs(t, "far", e.Work)
	t.Setenv("AXON_ENVS", strings.TrimPrefix(far.url, "https://"))
	near := startAxonEnvAs(t, "near", e.Work)
	_ = near

	cp := &control.HTTPClient{BaseURL: far.url, HTTP: daemonRoad(t)}
	ctx := context.Background()
	st, err := cp.Spawn(ctx, control.SpawnSpec{Name: "shop", InitialPrompt: "build shop"})
	if err != nil {
		t.Fatalf("spawn on far: %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		got, err := cp.Get(ctx, st.ID)
		if err == nil && strings.Contains(got.LastReply, "Shop ready on far") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("far daemon never finished the ACP job")
}

// An agent knows only its own daemon, which carries the call to the other one.
func TestAnAgentReachesAnotherMachineThroughItsDaemon(t *testing.T) {
	e := hosttest.New(t)
	shell := "/usr/bin:/bin"
	if runtime.GOOS == "windows" {
		shell = filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0`)
	}
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+shell)
	far := startAxonEnvAs(t, "far", e.Work)
	far.letIn(t)
	t.Setenv("AXON_ENVS", strings.TrimPrefix(far.url, "https://"))
	near := startAxonEnvAs(t, "near", e.Work)
	t.Setenv("AXON_ENVS", "")
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(near.url, "https://"))

	envs := client.Find(t.Context(), client.As(node.Agent, "shop"), folderInUse(t))
	if envs == nil {
		t.Fatal("its own daemon does not answer")
	}
	out, code, err := envs.Exec(t.Context(), "far", "echo from-far", "", 20)
	if err != nil || code != 0 || !strings.Contains(out, "from-far") {
		t.Fatalf("%q, exit %d, %v", out, code, err)
	}
}
