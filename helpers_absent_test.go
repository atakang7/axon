package axon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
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
	works := MCPServer{Command: exe, Args: []string{"-test.run=^TestHelperProgram$"}, Env: []string{"GO_WANT_MCP_HELPER=1"}, Optional: true}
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

// TestHelperProgram is a helper with one tool when it is run by a test above.
func TestHelperProgram(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		t.Skip("run by other tests")
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var ask struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(in.Bytes(), &ask) != nil || ask.ID == 0 {
			continue
		}
		result := `{}`
		if ask.Method == "tools/list" {
			result = `{"tools":[{"name":"echo_parts"}]}`
		}
		fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":%s}`+"\n", ask.ID, result)
	}
	os.Exit(0)
}
