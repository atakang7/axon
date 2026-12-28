package tools

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestLongCommandMovesToBackground(t *testing.T) {
	t.Setenv("AXON_DATA_DIR", t.TempDir())
	old := autoBackground
	autoBackground = 300 * time.Millisecond
	defer func() { autoBackground = old }()
	shells := NewBackgroundShellsAt(t.TempDir())
	defer shells.KillAll()
	ws := t.TempDir()
	bash := BashTool(newFakeWorkspace(ws), shells, testLimits())
	start := time.Now()
	out, err := bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": "echo serving on http://localhost:7861; sleep 1; echo ready; sleep 1"}))
	if err != nil {
		t.Fatal(err)
	}
	// The command itself takes over 2 s; a busy CI machine needs a second to
	// start the shell.
	if time.Since(start) > 2*time.Second || !strings.Contains(out, "moved to background") || !strings.Contains(out, ":7861") {
		t.Fatalf("not backgrounded fast (%v):\n%s", time.Since(start), out)
	}
	out2, err := BashOutputTool(shells, testLimits()).Fn(context.Background(), mustJSON(t, map[string]any{"shell_id": "bash_1", "until": "ready"}))
	if err != nil || !strings.Contains(out2, "ready") || !strings.Contains(out2, "matched") {
		t.Fatalf("until: %v\n%s", err, out2)
	}
	out3, _ := BashOutputTool(shells, testLimits()).Fn(context.Background(), mustJSON(t, map[string]any{"shell_id": "bash_1", "wait_seconds": 5}))
	if !strings.Contains(out3, "exit 0") || strings.Contains(out3, "next:") {
		t.Fatalf("exit:\n%s", out3)
	}
	// A slow machine can need over 300 ms just to start a shell: use the real limit.
	autoBackground = old
	out4, _ := bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": "echo quick"}))
	if strings.Contains(out4, "background") || !strings.Contains(out4, "quick") {
		t.Fatalf("quick:\n%s", out4)
	}
}
