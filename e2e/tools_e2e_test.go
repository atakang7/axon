package e2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/agents/coder/config"
	"github.com/atakang7/axon/agents/coder/host"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
	axon "github.com/atakang7/axon/runtime"
)

// TestAnAgentUsesEveryTool runs one agent in the real program through every
// tool it is offered, with a second daemon as the other machine. The model is
// a script; the tools are real. screenshot needs a browser and has its own test.
func TestAnAgentUsesEveryTool(t *testing.T) {
	path := []string{}
	for _, tool := range []string{"git", "bash"} {
		at, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s is not installed", tool)
		}
		path = append(path, filepath.Dir(at))
	}
	if runtime.GOOS == "windows" {
		path = append(path, filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0`))
	} else {
		path = append(path, "/usr/bin", "/bin")
	}
	e := hosttest.New(t)
	t.Setenv("AXON_TEST_PIDS", t.TempDir()) // the device tools are a program of their own
	t.Setenv("PATH", strings.Join(path, string(os.PathListSeparator)))
	other := filepath.Join(e.Root, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	d := startAxonEnv(t, other)
	d.letIn(t)
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(d.url, "https://"))
	t.Setenv("AXON_ENVS", "")
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	if err := os.WriteFile("dot.png", png, 0o644); err != nil {
		t.Fatal(err)
	}

	type args = map[string]any
	steps := []struct {
		tool string
		args args
		want string
	}{
		{"write_file", args{"path": "a.txt", "content": "one\ntwo\n"}, ""},
		{"git_checkpoint", args{"action": "save", "label": "before"}, "before"},
		{"edit", args{"path": "a.txt", "old_string": "two", "new_string": "three"}, ""},
		{"read_file", args{"path": "a.txt"}, "three"},
		{"grep", args{"pattern": "thr.e"}, "a.txt"},
		{"glob", args{"pattern": "**/*.txt"}, "a.txt"},
		{"git_checkpoint", args{"action": "list"}, "before"},
		{"git_checkpoint", args{"action": "restore"}, ""},
		{"read_file", args{"path": "a.txt"}, "two"},
		{"bash", args{"command": "cat a.txt | tr a-z A-Z"}, "TWO"},
		{"bash", args{"command": "echo started; sleep 60", "run_in_background": true}, "bash_"},
		{"bash_output", args{"shell_id": "bash_1", "until": "started", "wait_seconds": 10}, "started"},
		{"kill_shell", args{"shell_id": "bash_1"}, ""},
		{"view_image", args{"path": "dot.png"}, ""},
		{"env_list", args{}, "here"},
		{"env_put", args{"env": "here", "src": "a.txt", "path": "in/a.txt"}, ""},
		{"env_exec", args{"env": "here", "command": "echo from-the-box"}, "from-the-box"},
		{"env_output", args{"job": "env_1"}, "reported once"},
		{"env_fetch", args{"env": "here", "path": "in/a.txt", "dest": "back.txt"}, ""},
		{"read_file", args{"path": "back.txt"}, "two"},
	}
	offered := map[string]bool{}
	next := 0
	e.LLM.Script(func(_ int, body map[string]any) []string {
		tools, _ := body["tools"].([]any)
		if len(tools) == 0 { // the session's title
			return []string{hosttest.TextChunk("ok"), hosttest.UsageChunk(1, 1)}
		}
		for _, x := range tools {
			offered[x.(map[string]any)["function"].(map[string]any)["name"].(string)] = true
		}
		if next > 0 {
			last := ""
			for _, m := range body["messages"].([]any) {
				if m := m.(map[string]any); m["role"] == "tool" {
					last = fmt.Sprint(m["content"])
				}
			}
			s := steps[next-1]
			t.Logf("%s %v -> %.300s", s.tool, s.args, last)
			if !strings.Contains(last, s.want) || strings.HasPrefix(strings.ToLower(last), "error") {
				t.Errorf("%s %v answered %q, want %q", s.tool, s.args, last, s.want)
			}
		}
		if next == len(steps) {
			return []string{hosttest.TextChunk("All done."), hosttest.UsageChunk(1, 1)}
		}
		s := steps[next]
		next++
		b, _ := json.Marshal(s.args)
		return []string{hosttest.ToolChunk(fmt.Sprint("c", next), s.tool, string(b)), hosttest.UsageChunk(1, 1)}
	})
	out, stderr, err := runArgs(t, "-prompt", "use everything")
	if err != nil || !strings.Contains(out, "All done.") {
		t.Fatalf("run: %v\n%s\n%s", err, out, stderr)
	}
	for _, s := range steps {
		delete(offered, s.tool)
	}
	delete(offered, "screenshot")
	if len(offered) > 0 {
		t.Errorf("never used: %v", offered)
	}
}

type scriptedModel struct {
	step   int
	tools  []string
	system string
	calls  []struct {
		name string
		args map[string]any
		want string
	}
	t *testing.T
}

func (m *scriptedModel) Complete(_ context.Context, req axon.Request) (*axon.Msg, error) {
	if len(req.Tools) == 0 {
		if req.Stream.Token != nil {
			req.Stream.Token("title")
		}
		return &axon.Msg{Role: "assistant", Content: "title"}, nil
	}
	if len(m.tools) == 0 {
		for _, msg := range req.Messages {
			if msg.Role == "system" {
				m.system += msg.Content + "\n"
			}
		}
		for _, tool := range req.Tools {
			m.tools = append(m.tools, tool.Name)
		}
	}
	if m.step > 0 {
		var last string
		for _, msg := range req.Messages {
			if msg.Role == "tool" {
				last = msg.Content
			}
		}
		prev := m.calls[m.step-1]
		if !strings.Contains(last, prev.want) {
			m.t.Errorf("%s %v -> %q, want %q", prev.name, prev.args, last, prev.want)
		}
	}
	if m.step >= len(m.calls) {
		if req.Stream.Token != nil {
			req.Stream.Token("done")
		}
		return &axon.Msg{Role: "assistant", Content: "done"}, nil
	}
	c := m.calls[m.step]
	m.step++
	raw, _ := json.Marshal(c.args)
	tc := axon.ToolCall{ID: fmt.Sprintf("c%d", m.step), Type: "function"}
	tc.Function.Name = c.name
	tc.Function.Arguments = string(raw)
	return &axon.Msg{
		Role:      "assistant",
		ToolCalls: []axon.ToolCall{tc},
	}, nil
}

// folderInUse is a folder whose last user may still be closing when the test
// ends: a shell that was just stopped holds its folder a moment longer.
func folderInUse(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "axon-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for end := time.Now().Add(10 * time.Second); os.RemoveAll(dir) != nil && time.Now().Before(end); {
			time.Sleep(50 * time.Millisecond)
		}
	})
	return dir
}

// TestCoderRunsCommandCopyAndBackgroundJobOnSecondDevice verifies that Coder's
// newAgent wires device tools from outside the runtime and runs a real command,
// file copy, and background job against a real second daemon.
func TestCoderRunsCommandCopyAndBackgroundJobOnSecondDevice(t *testing.T) {
	if _, err := exec.LookPath("python"); err != nil {
		t.Skip("python not installed")
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	work := folderInUse(t)
	other := folderInUse(t)
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	if err := os.WriteFile(filepath.Join(work, "local.txt"), []byte("payload-from-coder\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := startAxonEnvAs(t, "lab", other)
	d.letIn(t)
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(d.url, "https://"))
	t.Setenv("AXON_ENVS", "")
	t.Setenv("AXON_BROWSER", "0")
	t.Setenv("AXON_BROTHER", "0")

	// The tools are a program of their own.
	t.Setenv("AXON_TEST_PIDS", t.TempDir())
	t.Setenv("AXON_TEST_EXEC_WAIT", "150ms")

	model := &scriptedModel{
		t: t,
		calls: []struct {
			name string
			args map[string]any
			want string
		}{
			{"env_list", map[string]any{}, "lab"},
			{"env_exec", map[string]any{"env": "lab", "command": "echo quick-from-lab"}, "quick-from-lab"},
			{"env_put", map[string]any{"env": "lab", "src": "local.txt", "path": "copied/local.txt"}, "copied"},
			{"env_fetch", map[string]any{"env": "lab", "path": "copied/local.txt", "dest": "fetched.txt"}, "copied"},
			{"env_exec", map[string]any{"env": "lab", "command": `python -c "import time; time.sleep(0.5); print('bg-finished')"`}, "still running on lab"},
			{"env_output", map[string]any{"job": "env_2", "wait_seconds": 30}, "bg-finished"},
		},
	}

	settings := axon.DefaultSettings()
	settings.Session.DataDir = filepath.Join(work, ".axon-data")
	ag, err := host.NewAgent(host.Launch{
		Cfg:      config.Config{SystemPrompt: "You are Coder."},
		Settings: settings,
		Model:    model,
	}, nil, 20)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	defer ag.Close()

	res, err := ag.Step(context.Background(), "run command, copy file, and run background job on lab")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if res.Assistant != "done" {
		t.Fatalf("assistant = %q, want done", res.Assistant)
	}
	got, err := os.ReadFile(filepath.Join(work, "fetched.txt"))
	if err != nil || string(got) != "payload-from-coder\n" {
		t.Fatalf("fetched.txt = %q, err=%v", got, err)
	}
	remoteGot, err := os.ReadFile(filepath.Join(other, "copied", "local.txt"))
	if err != nil || string(remoteGot) != "payload-from-coder\n" {
		t.Fatalf("remote copied/local.txt = %q, err=%v", remoteGot, err)
	}
}

// TestCoderWithoutDevicesHasNoDeviceToolsOrPrompt confirms that when no remote
// daemon is attached, Coder gets zero env_* tools and zero env_* prompt lines.
func TestCoderWithoutDevicesHasNoDeviceToolsOrPrompt(t *testing.T) {
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_BROWSER", "0")
	t.Setenv("AXON_BROTHER", "0")

	model := &scriptedModel{t: t}
	settings := axon.DefaultSettings()
	settings.Session.DataDir = filepath.Join(work, ".axon-data")
	ag, err := host.NewAgent(host.Launch{
		Cfg:      config.Config{SystemPrompt: "You are Coder."},
		Settings: settings,
		Model:    model,
	}, nil, 5)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	defer ag.Close()

	if _, err := ag.Step(context.Background(), "hello"); err != nil {
		t.Fatalf("Step: %v", err)
	}
	for _, name := range model.tools {
		if strings.HasPrefix(name, "env_") {
			t.Errorf("unexpected device tool %q when AXON_ENVS=off", name)
		}
	}
	for _, tok := range []string{"env_exec", "env_list", "env_put", "env_fetch", "env_output"} {
		if strings.Contains(model.system, tok) {
			t.Errorf("unexpected %q in system prompt when AXON_ENVS=off", tok)
		}
	}
}
