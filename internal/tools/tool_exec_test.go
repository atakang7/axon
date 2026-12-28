package tools

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestExecForegroundUsesPipefailWhenAvailable(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	ws := newFakeWorkspace(t.TempDir())
	tool := ExecTool(ws, NewBackgroundShellsAt(t.TempDir()), DefaultLimits())

	out, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{
		"command":    "false | true",
		"tail_lines": 5,
	}))
	if err != nil {
		t.Fatalf("Fn: %v", err)
	}
	if strings.Contains(out, "exit_code: 0") {
		t.Fatalf("pipeline failure was hidden by the last command: %s", out)
	}
	if !strings.Contains(out, "exit_code: 1") {
		t.Fatalf("out = %q, want exit_code: 1", out)
	}
}

func TestExecTimeoutIncludesDiagnosticHint(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	ws := newFakeWorkspace(t.TempDir())
	tool := ExecTool(ws, NewBackgroundShellsAt(t.TempDir()), DefaultLimits())

	out, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{
		"command":         "sleep 5",
		"timeout_seconds": 1,
		"tail_lines":      5,
	}))
	if err != nil {
		t.Fatalf("Fn: %v", err)
	}
	if !strings.Contains(out, "exit_code: -1") {
		t.Fatalf("out = %q, want exit_code: -1", out)
	}
	if !strings.Contains(out, "| tail") || !strings.Contains(out, "unclosed HTTP/SSE") {
		t.Fatalf("timeout output missing diagnostic hint: %q", out)
	}
}

func TestExecUnwrapsTrailingTailPipeSoPartialOutputSurvivesTimeout(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	ws := newFakeWorkspace(t.TempDir())
	tool := ExecTool(ws, NewBackgroundShellsAt(t.TempDir()), DefaultLimits())

	// Without unwrapping "| tail -5", tail buffers stdout until EOF and a timed-out
	// command loses all partial output. With unwrapping, "PARTIAL_LINE" survives.
	out, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{
		"command":         "(echo PARTIAL_LINE; sleep 5) | tail -5",
		"timeout_seconds": 1,
	}))
	if err != nil {
		t.Fatalf("Fn: %v", err)
	}
	if !strings.Contains(out, "exit_code: -1") {
		t.Fatalf("out = %q, want exit_code: -1", out)
	}
	if !strings.Contains(out, "PARTIAL_LINE") {
		t.Fatalf("partial output was lost on timeout: %q", out)
	}
}
