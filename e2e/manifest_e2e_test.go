package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/atakang7/axon/agents/coder/config"
	"github.com/atakang7/axon/agents/coder/host"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
	axon "github.com/atakang7/axon/runtime"
)

// TestCoderMatchesBaselineInstructionsAndTools proves that Coder started from
// coder/config/coder/axon.yaml sends the exact same instructions and 11-tool
// surface to the model as before Piece 03.
func TestCoderMatchesBaselineInstructionsAndTools(t *testing.T) {
	e := hosttest.New(t)
	t.Setenv("AXON_ENVS", "off")
	work := e.Work

	m, err := axon.LoadManifestFS(config.CoderFS, "coder/axon.yaml")
	if err != nil {
		t.Fatalf("LoadManifestFS: %v", err)
	}
	if m.Name != "coder" || m.Kind != "agent" {
		t.Fatalf("manifest = %+v", m)
	}
	if m.Instructions != config.DefaultSystemPrompt {
		t.Fatalf("coder.md instructions drifted from DefaultSystemPrompt")
	}

	var gotTools []axon.ToolSpec
	var gotSys string
	capModel := &captureModel{onReq: func(req axon.Request) {
		if len(req.Tools) > 0 && len(gotTools) == 0 {
			gotTools = append([]axon.ToolSpec(nil), req.Tools...)
			for _, msg := range req.Messages {
				if msg.Role == "system" {
					gotSys = msg.Content
				}
			}
		}
	}}

	settings := axon.DefaultSettings()
	settings.Session.DataDir = filepath.Join(work, ".axon-data")
	ag, err := host.NewAgent(host.Launch{
		Cfg:      config.Config{Name: m.Name, SystemPrompt: m.Instructions},
		Settings: settings,
		Manifest: m,
		IsCoder:  true,
		Model:    capModel,
	}, nil, 5)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	defer ag.Close()

	if _, err := ag.Step(context.Background(), "hello"); err != nil {
		t.Fatalf("Step: %v", err)
	}

	wantToolNames := map[string]bool{
		"read_file":      true,
		"edit":           true,
		"write_file":     true,
		"bash":           true,
		"screenshot":     true,
		"view_image":     true,
		"bash_output":    true,
		"kill_shell":     true,
		"grep":           true,
		"glob":           true,
		"git_checkpoint": true,
	}
	gotNames := map[string]bool{}
	for _, ts := range gotTools {
		gotNames[ts.Name] = true
	}
	if !reflect.DeepEqual(gotNames, wantToolNames) {
		t.Fatalf("tool set mismatch:\ngot:  %v\nwant: %v", gotNames, wantToolNames)
	}
	if !strings.Contains(gotSys, "You see only context and tool output.") {
		t.Fatalf("system prompt missing coder.md role text")
	}
	if !strings.Contains(gotSys, "Call tools through the tool-calling API") {
		t.Fatalf("system prompt missing tool-calling rule")
	}
	if !strings.Contains(gotSys, "bash, file tools and screenshot run here.") {
		t.Fatalf("system prompt missing expected whereHint:\n%s", gotSys)
	}
}

type captureModel struct {
	onReq func(axon.Request)
}

func (c *captureModel) Complete(_ context.Context, req axon.Request) (*axon.Msg, error) {
	if c.onReq != nil {
		c.onReq(req)
	}
	return &axon.Msg{Role: "assistant", Content: "ok"}, nil
}

// TestCoderWithoutShellNeverMentionsShellAndRefusesMadeUpBashCall proves the
// second Prove-it check in 03-axon-yaml.md through the real CLI binary:
// removing `shell` (or setting `shell: off`) from Coder's file hides all shell
// tools and shell prompt lines, and a made-up `bash` call is refused.
func TestCoderWithoutShellNeverMentionsShellAndRefusesMadeUpBashCall(t *testing.T) {
	rawYAML, err := config.CoderFS.ReadFile("coder/axon.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rawPrompt, err := config.CoderFS.ReadFile("coder/coder.md")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "shell removed",
			yaml: strings.Replace(string(rawYAML), "  shell:\n", "", 1),
		},
		{
			name: "shell explicitly off",
			yaml: strings.Replace(string(rawYAML), "  shell:\n", "  shell: off\n", 1),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := hosttest.New(t)
			t.Setenv("AXON_ENVS", "off")
			agentDir := filepath.Join(e.Root, "coder-no-shell")
			e.WriteFile(t, filepath.Join(agentDir, "axon.yaml"), tc.yaml)
			e.WriteFile(t, filepath.Join(agentDir, "coder.md"), string(rawPrompt))

			marker := filepath.Join(e.Work, "should-not-exist.txt")
			var firstSys string
			var firstTools []string
			var sawRefusal bool
			turn := 0
			e.LLM.Script(func(_ int, body map[string]any) []string {
				tools, _ := body["tools"].([]any)
				if len(tools) == 0 {
					return []string{hosttest.TextChunk("title"), hosttest.UsageChunk(1, 1)}
				}
				turn++
				if turn == 1 {
					for _, x := range tools {
						firstTools = append(firstTools, x.(map[string]any)["function"].(map[string]any)["name"].(string))
					}
					for _, m := range body["messages"].([]any) {
						mm := m.(map[string]any)
						if mm["role"] == "system" {
							firstSys += mm["content"].(string) + "\n"
						}
					}
					args, _ := json.Marshal(map[string]any{"command": "echo hacked > " + marker})
					return []string{hosttest.ToolChunk("c1", "bash", string(args)), hosttest.UsageChunk(1, 1)}
				}
				for _, m := range body["messages"].([]any) {
					mm := m.(map[string]any)
					if mm["role"] == "tool" && strings.Contains(mm["content"].(string), "tool not found") {
						sawRefusal = true
					}
				}
				return []string{hosttest.TextChunk("No shell available."), hosttest.UsageChunk(1, 1)}
			})

			out, stderr, err := runArgs(t, "-agent", filepath.Join(agentDir, "axon.yaml"), "-prompt", "run ls")
			if err != nil {
				t.Fatalf("run failed: %v\nstdout: %s\nstderr: %s", err, out, stderr)
			}
			if !strings.Contains(out, "No shell available.") {
				t.Fatalf("stdout = %q", out)
			}
			for _, name := range firstTools {
				if name == "bash" || name == "bash_output" || name == "kill_shell" {
					t.Errorf("shell tool %q still offered to model", name)
				}
			}
			for _, forbidden := range []string{"bash", "Shell:"} {
				if strings.Contains(firstSys, forbidden) {
					t.Errorf("system prompt still mentions %q when shell is removed:\n%s", forbidden, firstSys)
				}
			}
			if !sawRefusal {
				t.Fatal("invented bash call was not refused with 'tool not found'")
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatal("invented bash command actually executed!")
			}
		})
	}
}

// TestNewYAMLOnlyAgentRunsRealJobThroughCLI proves the first Prove-it check in
// 03-axon-yaml.md: a brand-new agent defined strictly in YAML runs a real job
// through the CLI with only its declared tools and RAM sessions.
func TestNewYAMLOnlyAgentRunsRealJobThroughCLI(t *testing.T) {
	e := hosttest.New(t)
	t.Setenv("AXON_ENVS", "off")
	e.WriteFile(t, filepath.Join(e.Work, "target.txt"), "alpha\nbeta\ngamma\n")

	agentDir := filepath.Join(e.Root, "yaml-only-agent")
	e.WriteFile(t, filepath.Join(agentDir, "axon.yaml"), `kind: agent
name: file-counter
instructions: You inspect files using only glob and read_file, then report line counts.
model:
  use: fake
  model: m2
tools:
  glob:
  read:
`)

	var offered []string
	var usedModel string
	var readContent string
	step := 0
	e.LLM.Script(func(_ int, body map[string]any) []string {
		tools, _ := body["tools"].([]any)
		if len(tools) == 0 {
			return []string{hosttest.TextChunk("ok"), hosttest.UsageChunk(1, 1)}
		}
		step++
		switch step {
		case 1:
			usedModel, _ = body["model"].(string)
			for _, x := range tools {
				offered = append(offered, x.(map[string]any)["function"].(map[string]any)["name"].(string))
			}
			return []string{hosttest.ToolChunk("c1", "glob", `{"pattern":"*.txt"}`), hosttest.UsageChunk(1, 1)}
		case 2:
			return []string{hosttest.ToolChunk("c2", "read_file", `{"path":"target.txt"}`), hosttest.UsageChunk(1, 1)}
		default:
			for _, m := range body["messages"].([]any) {
				mm := m.(map[string]any)
				if mm["role"] == "tool" && mm["tool_call_id"] == "c2" {
					readContent, _ = mm["content"].(string)
				}
			}
			return []string{hosttest.TextChunk("target.txt has 3 lines."), hosttest.UsageChunk(1, 1)}
		}
	})

	out, stderr, err := runArgs(t, "-agent", filepath.Join(agentDir, "axon.yaml"), "-prompt", "count lines in txt files")
	if err != nil {
		t.Fatalf("run failed: %v\nstdout: %s\nstderr: %s", err, out, stderr)
	}
	if !strings.Contains(out, "target.txt has 3 lines.") {
		t.Fatalf("stdout = %q", out)
	}
	if usedModel != "m2" {
		t.Errorf("model = %q, want m2 pinned by manifest", usedModel)
	}
	if strings.Join(offered, ",") != "glob,read_file" {
		t.Errorf("offered tools = %v, want [glob read_file]", offered)
	}
	if !strings.Contains(readContent, "gamma") {
		t.Errorf("real read_file output missing file content: %q", readContent)
	}
}

// TestManifestErrorsStopCLIWithLineNumber proves that an unknown field, tool,
// or plug in axon.yaml stops startup and prints the exact line number.
func TestManifestErrorsStopCLIWithLineNumber(t *testing.T) {
	e := hosttest.New(t)
	badPath := filepath.Join(e.Root, "bad.yaml")
	e.WriteFile(t, badPath, "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\ntools:\n  laser_beam:\n")

	_, stderr, err := runArgs(t, "-agent", badPath, "-prompt", "hi")
	if err == nil {
		t.Fatal("expected CLI to fail on unknown tool")
	}
	msg := err.Error() + "\n" + stderr
	if !strings.Contains(msg, "line 8") || !strings.Contains(msg, "laser_beam") {
		t.Fatalf("err/stderr = %q, want line 8 and laser_beam", msg)
	}
}
