package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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
	e := newCLIEnv(t)
	t.Setenv("PATH", strings.Join(path, string(os.PathListSeparator)))
	other := filepath.Join(e.root, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	d := startAxonEnv(t, other)
	t.Setenv("AXON_ENVS", strings.TrimPrefix(d.url, "http://"))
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
		{"update_dossier", args{"category": "preferences_and_rules", "key": "indent", "value": "never tabs"}, "kept"},
		{"env_list", args{}, "here"},
		{"env_put", args{"env": "here", "src": "a.txt", "path": "in/a.txt"}, ""},
		{"env_exec", args{"env": "here", "command": "echo from-the-box"}, "from-the-box"},
		{"env_output", args{"job": "env_1"}, "reported once"},
		{"env_fetch", args{"env": "here", "path": "in/a.txt", "dest": "back.txt"}, ""},
		{"read_file", args{"path": "back.txt"}, "two"},
	}
	offered := map[string]bool{}
	next := 0
	e.llm.reply = func(_ int, body map[string]any) []string {
		tools, _ := body["tools"].([]any)
		if len(tools) == 0 { // the session's title
			return []string{textChunk("ok"), usageChunk(1, 1)}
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
			return []string{textChunk("All done."), usageChunk(1, 1)}
		}
		s := steps[next]
		next++
		b, _ := json.Marshal(s.args)
		return []string{toolChunk(fmt.Sprint("c", next), s.tool, string(b)), usageChunk(1, 1)}
	}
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
