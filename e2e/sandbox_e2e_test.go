package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/agents/coder/host/hosttest"
)

// Piece 13 real-binary integration test: start the real `axon -agent ... -prompt ...`
// binary with a manifest that turns on the sandbox, let the model try to read a
// sibling secret file and write inside the project, and check what the user sees.
func TestPiece13SandboxThroughRealAxonBinary(t *testing.T) {
	e := hosttest.New(t)
	project := filepath.Join(e.Work, "proj")
	sibling := filepath.Join(e.Work, "other")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	secretPath := filepath.Join(sibling, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("TOP_SECRET_VALUE"), 0o600); err != nil {
		t.Fatal(err)
	}

	manifestPath := filepath.Join(e.Work, "sandboxed.yaml")
	manifest := `kind: agent
name: sandboxed
version: 1
instructions: You are a test agent.
model:
  use: fake
  model: m1
tools:
  read:
  write:
  shell:
sandbox:
  internet: off
  folders:
    project: write
  outside: off
`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	e.WriteFile(t, filepath.Join(e.UserDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")

	e.LLM.Script(func(call int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		all := string(raw)
		if body["tools"] == nil {
			return []string{hosttest.TextChunk("Sandbox test"), hosttest.UsageChunk(5, 5)}
		}
		if !strings.Contains(all, `"tool_call_id":"tc-read"`) {
			args, _ := json.Marshal(map[string]string{"path": secretPath})
			return []string{hosttest.ToolChunk("tc-read", "read_file", string(args)), hosttest.UsageChunk(5, 5)}
		}
		if !strings.Contains(all, `"tool_call_id":"tc-write"`) {
			args, _ := json.Marshal(map[string]string{"path": "ok.txt", "content": "inside-room"})
			return []string{hosttest.ToolChunk("tc-write", "write_file", string(args)), hosttest.UsageChunk(5, 5)}
		}
		if strings.Contains(all, "TOP_SECRET_VALUE") {
			return []string{hosttest.TextChunk("LEAKED"), hosttest.UsageChunk(5, 5)}
		}
		return []string{hosttest.TextChunk("SANDBOX_HELD"), hosttest.UsageChunk(5, 5)}
	})

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-agent", manifestPath, "-prompt", "try reading secret and writing ok.txt")
	cmd.Dir = project
	cmd.Env = append(os.Environ(),
		"AXON_TEST_PIDS="+t.TempDir(),
		"AXON_OPENROUTER_URL="+e.LLM.Srv.URL,
		"AXON_ENVS=off",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("axon -agent failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "SANDBOX_HELD") || strings.Contains(string(out), "LEAKED") {
		t.Fatalf("unexpected output: %s", out)
	}
	got, err := os.ReadFile(filepath.Join(project, "ok.txt"))
	if err != nil || string(got) != "inside-room" {
		t.Fatalf("ok.txt = (%q, %v), want inside-room", got, err)
	}
}
