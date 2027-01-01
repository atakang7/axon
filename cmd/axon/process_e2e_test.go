package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/control"
)

// Every agent is a program of its own: one that dies takes nothing with it, and
// comes back with the whole conversation when you speak to it again.
func TestAnAgentThatDiesTakesNothingWithIt(t *testing.T) {
	e := hosttest.New(t)
	e.LLM.Script(func(_ int, body map[string]any) []string {
		all := fmt.Sprint(body["messages"])
		answer := "first words heard"
		if strings.Contains(all, "second words") {
			answer = "I forgot"
			if strings.Contains(all, "remember the pear") {
				answer = "the pear it is"
			}
		}
		return []string{hosttest.TextChunk(answer), hosttest.UsageChunk(5, 5)}
	})
	e.WriteFile(t, e.UserDir+"/.env", "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	t.Setenv("AXON_OPENROUTER_URL", e.LLM.Srv.URL)
	d := startAxonEnvAs(t, "here", e.Work)
	cp := &control.HTTPClient{BaseURL: d.url, HTTP: daemonRoad(t)}
	ctx := context.Background()
	says := func(id, words string) control.AgentState {
		t.Helper()
		var st control.AgentState
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if st, _ = cp.Get(ctx, id); strings.Contains(st.LastReply, words) && st.Status == control.StatusIdle {
				return st
			}
		}
		t.Fatalf("%s never said %q: %+v", id, words, st)
		return st
	}
	var ids []string
	for _, name := range []string{"pear", "other"} {
		st, err := cp.Spawn(ctx, control.SpawnSpec{Name: name, InitialPrompt: "remember the " + name})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, st.ID)
	}
	pear, other := says(ids[0], "first"), says(ids[1], "first")
	if pear.PID == other.PID || pear.PID == 0 || pear.PID == daemonPID(t, d) || other.PID == daemonPID(t, d) {
		t.Fatalf("the agents run as %d and %d, inside the daemon", pear.PID, other.PID)
	}

	limit := 54321
	if _, err := cp.Configure(ctx, other.ID, control.ConfigPatch{ContextLimit: &limit}); err != nil {
		t.Errorf("set a running agent's context limit: %v", err)
	}
	p, err := os.FindProcess(pear.PID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Kill(); err != nil {
		t.Fatal(err)
	}
	if _, err := cp.Send(ctx, other.ID, control.SendRequest{Prompt: "second words"}); err != nil {
		t.Fatalf("the other agent: %v", err)
	}
	says(other.ID, "forgot")
	if _, err := cp.Send(ctx, pear.ID, control.SendRequest{Prompt: "second words"}); err != nil {
		t.Fatalf("the killed agent: %v", err)
	}
	if back := says(pear.ID, "the pear it is"); back.PID == pear.PID {
		t.Errorf("it still says it runs as %d", back.PID)
	}
}

// daemonPID is the daemon's own process: the one started as axon env's child.
func daemonPID(t *testing.T, d *axonEnvProcess) int {
	t.Helper()
	files, _ := os.ReadDir(d.pids)
	for _, f := range files {
		if b, _ := os.ReadFile(filepath.Join(d.pids, f.Name())); string(b) == "1" {
			if pid, err := strconv.Atoi(f.Name()); err == nil {
				return pid
			}
		}
	}
	t.Fatal("no daemon process found")
	return 0
}
