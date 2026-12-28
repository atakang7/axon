package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A refused choice changes nothing, not even the parts of it that were fine.
func TestARefusedChoiceChangesNothing(t *testing.T) {
	e := newCLIEnv(t)
	cfg, settings := bridgeSettings(t, e)
	b := startBridge(t, cfg, settings, sideModels{}, nil)
	b.fails(map[string]any{"type": "set_openrouter_opts", "web_search": true, "verbosity": "loud"}, "Invalid verbosity")
	b.fails(map[string]any{"type": "set_openrouter_opts", "verbosity": "low", "provider_sort": "luck"}, "Invalid provider sort")
	s := b.ok(map[string]any{"type": "get_state"})["state"].(map[string]any)
	if s["web_search"] != false || s["verbosity"] != "" {
		t.Errorf("web search %v, verbosity %q after refusals", s["web_search"], s["verbosity"])
	}
}

// The editor waits for the answer of what it asked, so a request that cannot
// be read is answered too.
func TestAnUnreadableRequestIsAnswered(t *testing.T) {
	e := newCLIEnv(t)
	cfg, settings := bridgeSettings(t, e)
	b := startBridge(t, cfg, settings, sideModels{}, nil)
	b.fails(map[string]any{"type": "set_context_limit", "tokens": "many"}, "")
	b.ok(map[string]any{"type": "get_state"})
}

// The editor is killed while Axon works: Axon ends by itself, in order.
func TestAnEditorThatDiesMidTurnLeavesNothingBehind(t *testing.T) {
	e := newCLIEnv(t)
	started := make(chan struct{}, 8)
	gone := make(chan struct{})
	e.llm.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		started <- struct{}{}
		for {
			fmt.Fprintf(w, "data: %s\n\n", textChunk("word "))
			w.(http.Flusher).Flush()
			select {
			case <-gone:
				return
			case <-r.Context().Done():
				return
			case <-time.After(time.Millisecond):
			}
		}
	})
	t.Cleanup(func() { close(gone) })
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-stdio")
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir())
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	lines := bufio.NewReader(out)
	next := func(want string) {
		for {
			l, err := lines.ReadString('\n')
			if err != nil {
				t.Fatalf("waiting for %s: %v", want, err)
			}
			if strings.Contains(l, want) {
				return
			}
		}
	}
	next(`"ready"`)
	step, _ := json.Marshal(map[string]any{"id": "1", "type": "step", "text": "go"})
	_, _ = in.Write(append(step, '\n'))
	<-started
	next(`"event"`)
	here := voicePath(cmd.Process.Pid, ".json")
	for end := time.Now().Add(10 * time.Second); !there(here); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the window never said it is there")
		}
	}
	_ = out.Close() // the way out breaks a moment before the way in
	time.Sleep(200 * time.Millisecond)
	_ = in.Close()
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("ended badly: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("still running without its editor")
	}
	if there(here) {
		t.Error("the closed window still says it is there")
	}
}
