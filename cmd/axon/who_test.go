package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/trust"
)

func TestWhoShowsActiveAgentsFirst(t *testing.T) {
	e := hosttest.New(t)
	keys, err := trust.Open(e.UserDir+"/keys", "test-box")
	if err != nil {
		t.Fatal(err)
	}
	w := state.NewWriter(state.WriterOptions{
		Machine:  "test-box",
		StateDir: t.TempDir(),
	})
	defer w.Close()

	now := time.Now().UTC()
	w.Record(state.Row{AgentID: "test-box:1", Machine: "test-box", AgentName: "done-agent", App: "prompt", State: state.Done, At: now.Add(-time.Minute)}, 0)
	w.Record(state.Row{AgentID: "test-box:2", Machine: "test-box", AgentName: "shop", App: "terminal", State: state.Working, Step: "bash", At: now.Add(-2 * time.Second)}, 0)
	w.Record(state.Row{AgentID: "test-box:3", Machine: "test-box", AgentName: "gate", App: "worker", State: state.NeedsYou, QuestionID: "q1", Question: "allow shell", At: now.Add(-1 * time.Second)}, 0)

	d := &daemon.Daemon{Name: "test-box", Keys: keys, StateDir: t.TempDir(), StateWriter: w}
	srv := httptest.NewUnstartedServer(d.Handler())
	srv.TLS = keys.ServerTLS()
	srv.StartTLS()
	defer srv.Close()

	// Point axon who at our test daemon (same local key folder).
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(srv.URL, "https://"))

	start := time.Now()
	out, _, err := runArgs(t, "who")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("axon who failed: %v\n%s", err, out)
	}
	if elapsed > time.Second {
		t.Fatalf("axon who took %v, want < 1s", elapsed)
	}
	if !strings.Contains(out, "needs_you") || !strings.Contains(out, "working") || !strings.Contains(out, "2 active") {
		t.Fatalf("who output unexpected:\n%s", out)
	}
	// needs_you and working must appear before done
	if strings.Index(out, "needs_you") > strings.Index(out, "done") || strings.Index(out, "working") > strings.Index(out, "done") {
		t.Fatalf("active agents did not sort before done:\n%s", out)
	}
}
