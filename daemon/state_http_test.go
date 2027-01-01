package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/trust"
)

func TestDaemonStateEndpointAndLiveStream(t *testing.T) {
	keys, err := trust.Open(t.TempDir(), "box-a")
	if err != nil {
		t.Fatal(err)
	}
	w := state.NewWriter(state.WriterOptions{
		Machine:  "box-a",
		StateDir: t.TempDir(),
	})
	defer w.Close()

	d := &Daemon{
		Name:        "box-a",
		Keys:        keys,
		StateDir:    t.TempDir(),
		StateWriter: w,
	}
	srv := httptest.NewUnstartedServer(d.Handler())
	srv.TLS = keys.ServerTLS()
	srv.StartTLS()
	defer srv.Close()

	cli := keys.Client(5 * time.Second)

	// Record an initial state before opening the stream.
	before := time.Now().UTC().Add(-time.Second)
	w.Record(state.Row{
		AgentID:   "box-a:101",
		SessionID: "s-1",
		AgentName: "coder",
		App:       "terminal",
		State:     state.Working,
		Step:      "bash",
	}, 0)

	// 1. GET /v1/state returns current state.
	resp, err := cli.Get(srv.URL + "/v1/state")
	if err != nil {
		t.Fatalf("GET /v1/state: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/state status = %d", resp.StatusCode)
	}
	var snap stateNowResponse
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Agents) != 1 || snap.Agents[0].AgentID != "box-a:101" || snap.Agents[0].Step != "bash" {
		t.Fatalf("unexpected /v1/state response: %+v", snap.Agents)
	}

	// 2. GET /v1/state/stream?since=<before> catches up on seq=1 AND streams seq=2 live.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/state/stream?since="+before.Format(time.RFC3339Nano), nil)
	streamResp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/state/stream: %v", err)
	}
	defer streamResp.Body.Close()

	got := make(chan state.Row, 4)
	go func() {
		sc := bufio.NewScanner(streamResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				var r state.Row
				if json.Unmarshal([]byte(data), &r) == nil {
					got <- r
				}
			}
		}
	}()

	// Catch-up row (seq=1)
	select {
	case r1 := <-got:
		if r1.AgentID != "box-a:101" || r1.Seq != 1 || r1.State != state.Working {
			t.Fatalf("catch-up row = %+v", r1)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for catch-up row")
	}

	// Live row (seq=2)
	w.Record(state.Row{
		AgentID:    "box-a:101",
		SessionID:  "s-1",
		AgentName:  "coder",
		App:        "terminal",
		State:      state.NeedsYou,
		QuestionID: "q-42",
		Question:   "run git push",
	}, 0)
	select {
	case r2 := <-got:
		if r2.AgentID != "box-a:101" || r2.Seq != 2 || r2.State != state.NeedsYou || r2.QuestionID != "q-42" {
			t.Fatalf("live row = %+v", r2)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for live row")
	}
}
