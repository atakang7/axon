package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/daemon"
)

// A slow remote command hands back a job instead of blocking the agent, and
// env_output collects it.
func TestEnvExecSlowCommandBecomesAJob(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	d := &daemon.Daemon{Name: "box", Folder: t.TempDir()}
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()
	e := &daemon.Envs{Addrs: []string{strings.TrimPrefix(srv.URL, "http://")}}
	old := envExecWait
	envExecWait = 50 * time.Millisecond
	defer func() { envExecWait = old }()

	call := func(tool Tool, args map[string]any) string {
		raw, _ := json.Marshal(args)
		out, err := tool.Fn(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	slow := `python -c "import time; time.sleep(0.4); print('done')"`
	out := call(envExecTool(e), map[string]any{"env": "box", "command": slow})
	if !strings.Contains(out, "env_1 still running on box") {
		t.Fatalf("want a job, got %q", out)
	}
	out = call(envOutputTool(e), map[string]any{"job": "env_1", "wait_seconds": 60})
	if !strings.Contains(out, "[box exit 0]") || !strings.Contains(out, "done") {
		t.Fatalf("want the result, got %q", out)
	}

	call(envExecTool(e), map[string]any{"env": "box", "command": slow})
	if out := call(envOutputTool(e), map[string]any{"job": "env_2", "stop": true}); !strings.Contains(out, "env_2 stopped") {
		t.Fatalf("want stopped, got %q", out)
	}
	if out := call(envExecTool(e), map[string]any{"env": "box", "command": "echo quick"}); !strings.Contains(out, "quick") {
		t.Fatalf("a quick command answers directly, got %q", out)
	}
}

// Nobody knows the id of a job whose env_exec was interrupted, so it must not
// be left running on the other machine.
func TestAnInterruptedEnvExecEndsItsCommand(t *testing.T) {
	defer func(d time.Duration) { envExecWait = d }(envExecWait)
	envExecWait = time.Minute
	t.Setenv("AXON_ENVS", "off")
	dir := t.TempDir()
	d := &daemon.Daemon{Name: "box", Folder: dir}
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()
	e := &daemon.Envs{Addrs: []string{strings.TrimPrefix(srv.URL, "http://")}}
	begun, late := filepath.Join(dir, "begun"), filepath.Join(dir, "late")
	raw, _ := json.Marshal(map[string]any{"env": "box", "command": fmt.Sprintf(
		`python -c "import time; open(r'%s','w'); time.sleep(1.5); open(r'%s','w')"`, begun, late)})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 3000; i++ { // a busy computer starts Python slowly
			if _, err := os.Stat(begun); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	if _, err := envExecTool(e).Fn(ctx, raw); err == nil {
		t.Fatal("the interrupted call reported a result")
	}
	if _, err := os.Stat(begun); err != nil {
		t.Fatal("the command never began")
	}
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(late); err == nil {
		t.Fatal("the command kept running")
	}
	if out, err := e.Wait(context.Background(), "env_1", 0); err == nil {
		t.Fatalf("a job was left behind: %s", out)
	}
}

// Stopping an agent, or starting over, ends what it left running elsewhere.
func TestCommandsElsewhereEndWithTheirAgent(t *testing.T) {
	for name, end := range map[string]func(*Agent){
		"stopped": func(a *Agent) { _ = a.Close() },
		"new":     (*Agent).Reset,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			srv := httptest.NewServer((&daemon.Daemon{Name: "box", Folder: dir}).Handler())
			defer srv.Close()
			t.Setenv("AXON_ENVS", strings.TrimPrefix(srv.URL, "http://"))
			t.Setenv("AXON_ENV_NEIGHBOURS", "off")
			old := envExecWait
			envExecWait = 50 * time.Millisecond
			defer func() { envExecWait = old }()

			work := t.TempDir()
			a, err := New(Config{Model: funcModel{}, SystemPrompt: "test", Cwd: work, Session: LoadOrCreateSessionAt(filepath.Join(work, "s.json"))})
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			if a.envs == nil {
				t.Fatal("the agent did not find the other machine")
			}
			begun, late := filepath.Join(dir, "begun"), filepath.Join(dir, "late")
			raw, _ := json.Marshal(map[string]any{"env": "box", "command": fmt.Sprintf(
				`python -c "import time; open(r'%s','w'); time.sleep(1.5); open(r'%s','w')"`, begun, late)})
			if out, err := envExecTool(a.envs).Fn(context.Background(), raw); err != nil || !strings.Contains(out, "still running") {
				t.Fatal(out, err)
			}
			for i := 0; ; i++ {
				if _, err := os.Stat(begun); err == nil {
					break
				}
				if i > 1000 {
					t.Fatal("the command never began")
				}
				time.Sleep(10 * time.Millisecond)
			}
			end(a)
			time.Sleep(2 * time.Second)
			if _, err := os.Stat(late); err == nil {
				t.Error("the command kept running on the other machine")
			}
		})
	}
}
