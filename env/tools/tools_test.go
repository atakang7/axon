package envtools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/env/client"
)

func TestToolsCapsConsecutiveFailuresAndResetsOnSuccess(t *testing.T) {
	tools := Tools(&client.Envs{Addrs: []string{"127.0.0.1:1"}})
	var execTool, listTool int
	for i, tool := range tools {
		switch tool.Name {
		case "env_exec":
			execTool = i
		case "env_list":
			listTool = i
		}
	}
	badArgs, _ := json.Marshal(map[string]any{"env": "missing", "command": "echo hi"})
	for i := 0; i < failCap; i++ {
		_, err := tools[execTool].Fn(context.Background(), badArgs)
		if err == nil || strings.Contains(err.Error(), "not run: env calls failed") {
			t.Fatalf("attempt %d: err = %v, want real failure before cap", i+1, err)
		}
	}
	_, err := tools[execTool].Fn(context.Background(), badArgs)
	if err == nil || !strings.Contains(err.Error(), "not run: env calls failed") {
		t.Fatalf("after cap: err = %v, want circuit-breaker refusal", err)
	}
	// A successful call (env_list returns a plain string when no envs answer) resets the counter.
	if _, err := tools[listTool].Fn(context.Background(), []byte(`{}`)); err != nil {
		t.Fatalf("probe after refusal failed: %v", err)
	}
	_, err = tools[execTool].Fn(context.Background(), badArgs)
	if err == nil || strings.Contains(err.Error(), "not run: env calls failed") {
		t.Fatalf("after reset: err = %v, want normal error instead of circuit breaker", err)
	}
}
