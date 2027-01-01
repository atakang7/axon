package axon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type recordingModel struct {
	reqs    []Request
	replies []*Msg
}

func (m *recordingModel) Complete(_ context.Context, req Request) (*Msg, error) {
	m.reqs = append(m.reqs, req)
	idx := len(m.reqs) - 1
	if idx < len(m.replies) {
		return m.replies[idx], nil
	}
	return &Msg{Role: "assistant", Content: "ok"}, nil
}

func TestManifestSmallestAgentWorksInRAMWithNoTools(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "axon.yaml")
	err := os.WriteFile(manifestPath, []byte(`
name: one-liner
instructions: Answer every question in one short sentence.
model:
  use: testplug
  model: tiny-1
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}

	m, err := LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.Kind != "agent" || m.Name != "one-liner" {
		t.Fatalf("got kind=%q name=%q", m.Kind, m.Name)
	}

	model := &recordingModel{replies: []*Msg{{Role: "assistant", Content: "Four."}}}
	work := t.TempDir()
	ag, err := NewFromManifest(m, ManifestOptions{
		Model: model,
		Cwd:   work,
	})
	if err != nil {
		t.Fatalf("NewFromManifest: %v", err)
	}
	defer ag.Close()

	res, err := ag.Step(context.Background(), "What is 2+2?")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if res.Assistant != "Four." {
		t.Fatalf("assistant = %q, want Four.", res.Assistant)
	}
	if len(model.reqs) == 0 {
		t.Fatal("model was never called")
	}
	if got := len(model.reqs[0].Tools); got != 0 {
		t.Fatalf("smallest agent got %d tools, want 0: %+v", got, model.reqs[0].Tools)
	}
	if ag.SessionPath() != "" {
		t.Fatalf("expected RAM session with empty path, got %q", ag.SessionPath())
	}
	// Verify nothing was written to disk in the work dir.
	entries, err := os.ReadDir(work)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("RAM session wrote files to disk: %v", entries)
	}
}

func TestManifestToolsListedMeansAllowedAndOffTrap(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "axon.yaml")
	err := os.WriteFile(manifestPath, []byte(`
kind: agent
name: reader-only
instructions: Only read files.
model:
  use: testplug
  model: m1
tools:
  read:
  shell: off
  write: false
  edit: no
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}

	m, err := LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	// Simulate a model that tries to call bash even though shell is off.
	tc := ToolCall{ID: "call-1", Type: "function"}
	tc.Function.Name = "bash"
	tc.Function.Arguments = `{"command":"echo pwned"}`
	model := &recordingModel{
		replies: []*Msg{
			{Role: "assistant", ToolCalls: []ToolCall{tc}},
			{Role: "assistant", Content: "cannot run shell"},
		},
	}

	ag, err := NewFromManifest(m, ManifestOptions{
		Model: model,
		Cwd:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewFromManifest: %v", err)
	}
	defer ag.Close()

	res, err := ag.Step(context.Background(), "run echo hi")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if res.Assistant != "cannot run shell" {
		t.Fatalf("assistant = %q", res.Assistant)
	}
	if len(model.reqs[0].Tools) != 1 || model.reqs[0].Tools[0].Name != "read_file" {
		t.Fatalf("tools = %+v, want only [read_file]", model.reqs[0].Tools)
	}
	// Verify the second request saw the refusal for the invented bash call.
	var sawRefusal bool
	for _, msg := range model.reqs[1].Messages {
		if msg.Role == "tool" && msg.ToolCallID == "call-1" && strings.Contains(msg.Content, "tool not found") {
			sawRefusal = true
		}
	}
	if !sawRefusal {
		t.Fatalf("invented bash call was not refused: %+v", model.reqs[1].Messages)
	}
}

func TestManifestUnknownFieldToolOrPlugReportsLineNumber(t *testing.T) {
	cases := []struct {
		name     string
		yaml     string
		wantLine string
		wantWord string
	}{
		{
			name:     "unknown top-level field",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nbogus_key: 123\nmodel:\n  use: fake\n  model: m1\n",
			wantLine: "line 4",
			wantWord: "bogus_key",
		},
		{
			name:     "unknown model field",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\n  unknown_knob: true\n",
			wantLine: "line 7",
			wantWord: "unknown_knob",
		},
		{
			name:     "unknown tool",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\ntools:\n  read:\n  teleport:\n",
			wantLine: "line 9",
			wantWord: "teleport",
		},
		{
			name:     "unknown tool even when off",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\ntools:\n  teleport: off\n",
			wantLine: "line 8",
			wantWord: "teleport",
		},
		{
			name:     "invalid tool scalar value",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\ntools:\n  shell: maybe\n",
			wantLine: "line 8",
			wantWord: "shell",
		},
		{
			name:     "unknown model plug",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: no_such_plug\n  model: m1\n",
			wantLine: "line 5",
			wantWord: "no_such_plug",
		},
		{
			name:     "unknown sessions plug",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\nstorage:\n  sessions:\n    use: mongo\n",
			wantLine: "line 9",
			wantWord: "mongo",
		},
		{
			name:     "unknown memory plug",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\nstorage:\n  memory:\n    use: mongo\n",
			wantLine: "line 9",
			wantWord: "mongo",
		},
		{
			name:     "unknown memory plug in one word",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\nstorage:\n  memory: mongo\n",
			wantLine: "line 8",
			wantWord: "mongo",
		},
		{
			name:     "unknown memory field",
			yaml:     "kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\nstorage:\n  memory:\n    use: file\n    url: x\n",
			wantLine: "line 10",
			wantWord: "url",
		},
	}

	settings := DefaultSettings()
	settings.Providers = map[string]Endpoint{
		"fake": {BaseURL: "http://127.0.0.1:1", Models: map[string]ModelOptions{"m1": {}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "axon.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			m, err := LoadManifest(path)
			if err == nil {
				_, err = NewFromManifest(m, ManifestOptions{Settings: settings, Cwd: t.TempDir()})
			}
			if err == nil {
				t.Fatal("expected validation error, got nil")
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantLine) || !strings.Contains(msg, tc.wantWord) {
				t.Fatalf("error = %q, want both %q and %q", msg, tc.wantLine, tc.wantWord)
			}
		})
	}
}

func TestManifestNewYAMLOnlyAgentDoesRealJob(t *testing.T) {
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "alpha.txt"), []byte("hello world\nsecond line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "notes.md"), []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	agentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentDir, "prompt.md"), []byte("You inspect text files and report their contents."), 0o644); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(agentDir, "axon.yaml")
	if err := os.WriteFile(manifestPath, []byte(`
kind: agent
name: inspector
version: 1
instructions: prompt.md
model:
  use: testplug
  model: m1
tools:
  glob:
  read:
`), 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.Instructions != "You inspect text files and report their contents." {
		t.Fatalf("instructions = %q", m.Instructions)
	}

	tc1 := ToolCall{ID: "c1", Type: "function"}
	tc1.Function.Name = "glob"
	tc1.Function.Arguments = `{"pattern":"*.txt"}`
	tc2 := ToolCall{ID: "c2", Type: "function"}
	tc2.Function.Name = "read_file"
	tc2.Function.Arguments = `{"path":"alpha.txt"}`

	model := &recordingModel{
		replies: []*Msg{
			{Role: "assistant", ToolCalls: []ToolCall{tc1}},
			{Role: "assistant", ToolCalls: []ToolCall{tc2}},
			{Role: "assistant", Content: "Found alpha.txt with hello world."},
		},
	}

	ag, err := NewFromManifest(m, ManifestOptions{Model: model, Cwd: work})
	if err != nil {
		t.Fatalf("NewFromManifest: %v", err)
	}
	defer ag.Close()

	res, err := ag.Step(context.Background(), "Find txt files and read them.")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !strings.Contains(res.Assistant, "alpha.txt") {
		t.Fatalf("assistant = %q", res.Assistant)
	}
	// Check that real glob and real read_file results arrived.
	var sawGlob, sawRead bool
	for _, msg := range model.reqs[2].Messages {
		if msg.Role == "tool" && msg.ToolCallID == "c1" && strings.Contains(msg.Content, "alpha.txt") {
			sawGlob = true
		}
		if msg.Role == "tool" && msg.ToolCallID == "c2" && strings.Contains(msg.Content, "hello world") {
			sawRead = true
		}
	}
	if !sawGlob || !sawRead {
		t.Fatalf("expected real glob (%v) and read_file (%v) results", sawGlob, sawRead)
	}
}

func TestNoExcludeBuiltinsInRuntime(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "ExcludeBuiltins") || strings.Contains(string(data), "excludeBuiltins") {
			t.Errorf("%s still references ExcludeBuiltins; listed-means-allowed replaces it", name)
		}
	}
}
