package axon

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// A helper that does not start costs its own tools, not the user's wish.
func TestAHelperThatDoesNotStartDoesNotStopTheWork(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := baseConfig(t)
	var asked []string
	cfg.Model = fakeModelFunc(func(_ context.Context, r Request) (*Msg, error) {
		asked = append(asked, r.Messages[len(r.Messages)-1].Content)
		return &Msg{Role: "assistant", Content: "done"}, nil
	})
	var told []string
	cfg.OnEvent = func(_ context.Context, e Event) {
		if e.Kind == KindInfo && strings.Contains(e.Text, "going on without") {
			told = append(told, e.Text)
		}
	}
	works := MCPServer{Command: exe, Args: []string{"-test.run=^TestHelperMCPServer$"}, Env: []string{"GO_WANT_MCP_HELPER=1"}, Optional: true}
	broken := MCPServer{Command: "no-such-helper", Args: []string{"-y", "@shop/browser", "--key", "sk-secret"}, Optional: true}
	cfg.MCPServers = []MCPServer{broken, works}

	a, err := New(cfg)
	if err != nil {
		t.Fatalf("the session did not start: %v", err)
	}
	defer a.Close()
	for range 2 {
		if _, err := a.Step(context.Background(), "say hello"); err != nil {
			t.Fatal(err)
		}
	}
	if len(told) != 1 || !strings.Contains(told[0], "no-such-helper browser") || strings.Contains(told[0], "sk-secret") {
		t.Errorf("the user should hear once which helper is missing: %q", told)
	}
	if len(asked) != 2 || !strings.Contains(asked[1], "no-such-helper browser") {
		t.Errorf("the model should know on every turn: %q", asked)
	}
	has := false
	for _, tool := range a.tools {
		has = has || tool.Name == "echo_parts"
	}
	if !has {
		t.Error("the helper that did start lost its tools")
	}

	// Two helpers with the same tools: the first one's count.
	cfg.MCPServers = []MCPServer{works, works}
	twice, err := New(cfg)
	if err != nil {
		t.Fatalf("two helpers with the same tool stopped the start: %v", err)
	}
	defer twice.Close()
	if note := twice.absentNote(); !strings.Contains(note, `"echo_parts" of`) {
		t.Errorf("the tool left out should be named: %q", note)
	}

	cfg.MCPServers = []MCPServer{{Command: "no-such-helper"}}
	if _, err := New(cfg); err == nil {
		t.Error("a server that is not optional must still stop the start")
	}
}

// A helper that dies in the middle of the work is there again for the next
// call; what it died over is not done twice behind the user's back.
func TestAHelperThatDiesIsStartedAgain(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, tools, err := startMCP(MCPServer{Command: exe, Args: []string{"-test.run=^TestHelperMCPServer$"},
		Env: []string{"GO_WANT_MCP_HELPER=1", "MCP_CUSTOM_VAL=kept"}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := context.Background()
	call := func(name string) (string, error) {
		for _, tool := range tools {
			if tool.Name == name {
				return tool.Fn(ctx, nil)
			}
		}
		t.Fatalf("no tool %s", name)
		return "", nil
	}
	for range 2 { // not only once
		if _, err := call("die_tool"); err == nil || !strings.Contains(err.Error(), "may or may not have been done") {
			t.Fatalf("a call the helper died over should say so: %v", err)
		}
		out, err := call("env_check")
		if err != nil || !strings.Contains(out, "custom=kept") || !strings.Contains(out, "was started again") {
			t.Fatalf("the helper should be back and say it is new: %q, %v", out, err)
		}
		if out, err = call("env_check"); err != nil || strings.Contains(out, "started again") {
			t.Fatalf("it should be said once: %q, %v", out, err)
		}
	}

	// A big answer, such as a picture of a large page, arrives whole.
	if out, err := call("big_tool"); err != nil || len(out) != 12<<20 {
		t.Fatalf("of a big answer came %d bytes, %v", len(out), err)
	}

	// Its pipe is gone, but nobody has noticed the death yet.
	h.client.mu.Lock()
	h.client.stdin.Close()
	h.client.mu.Unlock()
	if out, err := call("env_check"); err != nil || !strings.Contains(out, "custom=kept") {
		t.Fatalf("a request that never arrived should be asked again: %q, %v", out, err)
	}

	// Many at once start it once.
	_, _ = call("die_tool")
	var wg sync.WaitGroup
	var starts atomic.Int32
	for range 8 {
		wg.Go(func() {
			out, err := call("env_check")
			if err != nil {
				t.Error(err)
			}
			if strings.Contains(out, "started again") {
				starts.Add(1)
			}
		})
	}
	wg.Wait()
	if starts.Load() != 1 {
		t.Errorf("started %d times", starts.Load())
	}

	h.Close()
	if _, err := call("env_check"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("a closed helper must stay closed: %v", err)
	}
}
