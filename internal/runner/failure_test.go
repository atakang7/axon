package runner

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

// As a subprocess this test binary stands in for a CLI whose turn fails: it
// prints AXON_FAIL_OUTPUT and exits with AXON_FAIL_EXIT, before flags are parsed.
func init() {
	out := os.Getenv("AXON_FAIL_OUTPUT")
	if out == "" {
		return
	}
	fmt.Println(out)
	if os.Getenv("AXON_FAIL_EXIT") == "1" {
		os.Exit(1)
	}
	os.Exit(0)
}

// A failed turn must never pass for finished work: a Cycle would verify it.
func TestFailedTurnIsAnError(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, runner, out, exit, want string }{
		{"claude login expired", "claude", `{"type":"result","is_error":true,"result":"OAuth session expired"}`, "0", "claude: OAuth session expired"},
		{"claude error without text", "claude", `{"type":"result","is_error":true,"subtype":"error_max_turns"}`, "0", "claude: turn failed: error_max_turns"},
		{"claude exit after partial text", "claude", `{"type":"assistant","message":{"content":[{"type":"text","text":"half"}]}}`, "1", "claude: half"},
		{"codex turn failed", "codex", `{"type":"turn.failed","error":{"message":"usage limit reached"}}`, "0", "codex: usage limit reached"},
		{"codex exit after partial text", "codex", `{"type":"item.completed","item":{"type":"agent_message","text":"half"}}`, "1", "codex: half"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AXON_FAIL_OUTPUT", tc.out)
			t.Setenv("AXON_FAIL_EXIT", tc.exit)
			var h control.WorkerHandle
			if tc.runner == "claude" {
				h = &claudeHandle{cli: newCLI(exe, t.TempDir(), nil, "", "")}
			} else {
				h = &codexHandle{cli: newCLI(exe, t.TempDir(), nil, "", "")}
			}
			reply, err := h.Step(context.Background(), "go", nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) || reply != "" {
				t.Fatalf("Step = %q, %v; want error %q", reply, err, tc.want)
			}
		})
	}
}
