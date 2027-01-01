package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/control"
)

// A daemon killed in the middle of a job comes back to it, and to the one that
// waited behind it.
func TestAJobOutlivesTheDaemon(t *testing.T) {
	e := hosttest.New(t)
	began, release := make(chan struct{}, 20), make(chan struct{})
	e.LLM.Script(func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		said := string(raw)
		last := said[strings.LastIndex(said, `"role":"user"`)-200*min(1, strings.LastIndex(said, `"role":"user"`)/200):]
		if body["tools"] != nil && strings.Contains(last, "FIRST-JOB") && !strings.Contains(said, "was interrupted") {
			began <- struct{}{}
			<-release
		}
		if strings.Contains(last, "SECOND-JOB") {
			return []string{hosttest.TextChunk("second is done"), hosttest.UsageChunk(5, 5)}
		}
		return []string{hosttest.TextChunk("first is done"), hosttest.UsageChunk(5, 5)}
	})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	d := startAxonEnvAs(t, "here", e.Work)
	cp := &control.HTTPClient{BaseURL: d.url, HTTP: daemonRoad(t)}
	st, err := cp.Spawn(t.Context(), control.SpawnSpec{Name: "shop", InitialPrompt: "FIRST-JOB"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-began:
	case <-time.After(15 * time.Second):
		t.Fatal("the job never began")
	}
	if _, err := cp.Send(t.Context(), st.ID, control.SendRequest{Prompt: "SECOND-JOB", Mode: control.ModeQueue}); err != nil {
		t.Fatal(err)
	}
	d.killDaemon()
	close(release)
	d.wait(t)
	var got control.AgentState
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if got, err = cp.Get(t.Context(), st.ID); err == nil && strings.Contains(got.LastReply, "second is done") && got.Turn >= 3 {
			return
		}
	}
	t.Fatalf("after the restart: %+v, %v", got, err)
}
