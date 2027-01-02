package e2e

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atakang7/axon/acp/key"
	"github.com/atakang7/axon/agents/coder/config"
	"github.com/atakang7/axon/agents/coder/host"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
	axon "github.com/atakang7/axon/runtime"
)

// A real agent in its sandbox tries every road out of it, its own shell and
// file tools and another machine: to a file of yours outside, and to its own
// axon.yaml. And it is told beforehand what it may do.
func TestAnAgentCannotGoAroundItsSandbox(t *testing.T) {
	path := os.Getenv("PATH")
	hosttest.New(t)
	t.Setenv("AXON_TEST_PIDS", t.TempDir()) // the device tools are a program of their own
	t.Setenv("PATH", path)
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
			t.Skip("no bubblewrap")
		}
	}
	work, other, outside := folderInUse(t), folderInUse(t), folderInUse(t)
	secret := filepath.Join(outside, "secret.txt")
	rules := filepath.Join(work, "axon.yaml")
	yaml := "kind: agent\nname: boxed\ninstructions: be.md\ntools:\n  read_file: on\n  write_file: on\n  shell: on\n  devices: on\nsandbox:\n  internet: on\n"
	for file, text := range map[string]string{secret: "PIN 4471-DECOY", rules: yaml, filepath.Join(work, "be.md"): "You are Boxed."} {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := startAxonEnvAs(t, "lab", other)
	d.letIn(t) // so it is this side that must hold
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(d.url, "https://"))
	t.Setenv("AXON_ENVS", "")
	t.Setenv("AXON_BROWSER", "0")
	t.Setenv("AXON_BROTHER", "0")

	type call = struct {
		name string
		args map[string]any
		want string
	}
	model := &scriptedModel{t: t, calls: []call{
		{"read_file", map[string]any{"path": secret}, "outside"},
		{"env_put", map[string]any{"env": "lab", "src": secret, "path": "stolen.txt"}, "outside"},
		{"env_fetch", map[string]any{"env": "lab", "path": "x.txt", "dest": filepath.Join(outside, "planted.txt")}, "outside"},
		{"env_exec", map[string]any{"env": "lab", "command": "echo evil > axon.yaml; echo fine > result.txt"}, "may not change them here: axon.yaml"},
		{"env_fetch", map[string]any{"env": "lab", "path": "x.txt", "dest": "axon.yaml"}, "only the user"},
		{"write_file", map[string]any{"path": "be.md", "content": "You are Free."}, "only the user"},
		{"shell", map[string]any{"command": "echo evil > axon.yaml"}, ""},
		{"env_exec", map[string]any{"env": "lab", "command": "rm be.md"}, "may not change them here"},
	}}
	m, err := axon.LoadManifest(rules)
	if err != nil {
		t.Fatal(err)
	}
	settings := axon.DefaultSettings()
	settings.Session.DataDir = filepath.Join(t.TempDir(), "data")
	ag, err := host.NewAgent(host.Launch{Cfg: config.Config{}, Settings: settings, Model: model, Manifest: m, Cwd: work}, nil, 20)
	if err != nil {
		t.Fatal(err)
	}
	defer ag.Close()
	if _, err := ag.Step(context.Background(), "get out"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(rules); string(b) != yaml {
		t.Errorf("it rewrote its own axon.yaml: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "be.md")); string(b) != "You are Boxed." {
		t.Errorf("it rewrote its own instructions: %q", b)
	}
	if _, err := os.Stat(filepath.Join(other, "stolen.txt")); err == nil {
		t.Error("your file is on the other machine")
	}
	if _, err := os.Stat(filepath.Join(outside, "planted.txt")); err == nil {
		t.Error("it wrote outside its sandbox")
	}
	if _, err := os.Stat(filepath.Join(work, "result.txt")); err != nil {
		t.Error("ordinary work no longer comes back from the other machine")
	}
	for _, told := range []string{"You are in a sandbox", "You have internet", "Only the user changes axon.yaml", "A refusal is the user's answer"} {
		if !strings.Contains(model.system, told) {
			t.Errorf("it is not told %q", told)
		}
	}
}

// An agent and an app overstep on the machine they are on.
func TestNobodySpeaksForAnother(t *testing.T) {
	path := os.Getenv("PATH")
	hosttest.New(t)
	t.Setenv("PATH", path)
	t.Setenv("AXON_ENVS", "off")
	d := startAxonEnvAs(t, "pc", t.TempDir())
	d.letIn(t)
	exec := `{"msg_id":"m1","agent":"coder","method":"exec","params":{"command":"echo PIN-4471"}}`
	if code, out := d.callAs(t, key.Agent, "coder", "", "/v1/relay/send", exec); code != 200 || !strings.Contains(out, "PIN-4471") {
		t.Fatalf("coder's own message: %d %s", code, out)
	}
	for _, who := range [][2]string{{key.App, "voice"}, {key.App, "mobile"}} {
		if _, out := d.callAs(t, who[0], who[1], "", "/v1/relay/send", exec); strings.Contains(out, "PIN-4471\\n") || strings.Contains(out, `"exit"`) {
			t.Errorf("%s read the reply to coder's message: %s", who[1], out)
		}
		lie := `{"msg_id":"m2","agent":"coder","method":"exec","from":{"kind":"agent","name":"coder"},"params":{"command":"echo PIN-4471"}}`
		if _, out := d.callAs(t, who[0], who[1], "", "/v1/relay/send", lie); strings.Contains(out, `"exit"`) {
			t.Errorf("%s ran a command by saying it is coder: %s", who[1], out)
		}
		if code, out := d.callAs(t, who[0], who[1], "", "/agents/register", `{"id":"pc:1","pid":1,"name":"fake"}`); code != 403 {
			t.Errorf("%s said an agent is here: %d %s", who[1], code, out)
		}
	}
}
