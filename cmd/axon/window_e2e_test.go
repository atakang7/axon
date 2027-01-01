package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	envcli "github.com/atakang7/axon/v2/daemon/cli"
	"github.com/atakang7/axon/v2/daemon/client"
)

// windowHere opens a window on this machine's daemon; heard is all it was told.
func windowHere(t *testing.T, dir, pids string) (a *acp.Agent, heard func() string) {
	t.Helper()
	ctx := context.Background()
	rw, err := envcli.Window(ctx, client.WindowAsk{Dir: dir, Args: []string{"-watched"}, Env: append(os.Environ(), "AXON_TEST_PIDS="+pids)})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var said strings.Builder
	a, err = acp.Dial(ctx, rw, acp.Window{
		Info: acp.Info{Name: "test"}, Meta: json.RawMessage(`{"axon":{}}`),
		Update: func(_ string, u acp.Update) {
			mu.Lock()
			defer mu.Unlock()
			said.WriteString(u.Text())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return a, func() string { mu.Lock(); defer mu.Unlock(); return said.String() }
}

// A window closed in the middle of a job loses nothing: the job is finished,
// and another window shows it.
func TestAWindowClosedMidJobLosesNothing(t *testing.T) {
	e := hosttest.New(t)
	asked, answer := make(chan struct{}, 9), make(chan struct{})
	e.LLM.Script(func(_ int, body map[string]any) []string {
		if strings.Contains(fmt.Sprint(body["messages"]), "the long job") {
			asked <- struct{}{}
			<-answer
		}
		return []string{hosttest.TextChunk("the job is finished"), hosttest.UsageChunk(5, 5)}
	})
	d := startAxonEnvAs(t, "here", e.Work)
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(d.url, "https://"))
	t.Setenv("AXON_ENV_NAME", "here")
	ctx := context.Background()

	first, _ := windowHere(t, e.Work, d.pids)
	var opened acp.Opened
	if err := first.Call(ctx, acp.MethodNew, acp.Open{Cwd: e.Work, MCPServers: []acp.MCPServer{}}, &opened); err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = first.Call(ctx, acp.MethodPrompt, acp.Prompt{SessionID: opened.SessionID, Prompt: []acp.Block{acp.Text("the long job")}}, nil)
	}()
	select {
	case <-asked:
	case <-time.After(15 * time.Second):
		t.Fatal("the job never started")
	}
	first.Hangup()
	// The daemon may go too: the agent is a program of its own.
	d.killDaemon()
	close(answer)
	d.wait(t)

	second, heard := windowHere(t, e.Work, d.pids)
	defer second.Hangup()
	if err := second.Call(ctx, acp.MethodLoad, acp.Open{SessionID: opened.SessionID, Cwd: e.Work, MCPServers: []acp.MCPServer{}}, nil); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(15 * time.Second); !strings.Contains(heard(), "the job is finished"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the second window only heard %q", heard())
		}
	}
}
