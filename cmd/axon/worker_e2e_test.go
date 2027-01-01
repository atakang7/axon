package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/control"
)

// Two computers: each daemon exposes /v1/acp and a client targeting either
// machine spawns, drives, and inspects agents over ACP.
func TestTwoDaemonsWorkAsOne(t *testing.T) {
	e := hosttest.New(t)
	e.LLM.Reply = func(_ int, _ map[string]any) []string {
		return []string{hosttest.TextChunk("Shop ready on far"), hosttest.UsageChunk(5, 5)}
	}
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
