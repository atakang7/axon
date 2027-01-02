package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// Two calls run at once, and the one the agent gives up on ends at once.
func TestAnAgentCanGiveUpOnACall(t *testing.T) {
	in, agent := io.Pipe()
	answers, out := io.Pipe()
	begun := make(chan bool, 1)
	tools := []Tool{
		{Name: "slow", Schema: map[string]any{"type": "object"}, Fn: func(ctx context.Context, _ json.RawMessage) (string, error) {
			begun <- true
			<-ctx.Done()
			return "", ctx.Err()
		}},
		{Name: "quick", Schema: map[string]any{"type": "object"}, Fn: func(_ context.Context, args json.RawMessage) (string, error) {
			return "got " + string(args), nil
		}},
	}
	ended := make(chan error, 1)
	go func() { ended <- Serve(context.Background(), in, out, "1", tools) }()
	heard := bufio.NewScanner(answers)
	say := func(line string) { _, _ = fmt.Fprintln(agent, line) }
	hear := func(want ...string) {
		t.Helper()
		heard.Scan()
		for _, w := range want {
			if !strings.Contains(heard.Text(), w) {
				t.Fatalf("heard %s, want %s", heard.Text(), w)
			}
		}
	}
	say(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	hear("2025-06-18", "axon-devices")
	say(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	say(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	hear(`"slow"`, `"quick"`, `"inputSchema"`)
	say(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"slow"}}`)
	<-begun
	say(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"quick","arguments":{"a":1}}}`)
	hear(`"id":4`, `got {`, `"isError":false`)
	say(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}`)
	hear(`"id":3`, "context canceled", `"isError":true`)
	_ = agent.Close()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("it did not end with its agent")
	}
}
