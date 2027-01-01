package daemon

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

	"github.com/atakang7/axon/v2/daemon/client"
	devicetools "github.com/atakang7/axon/v2/daemon/tools"
	axon "github.com/atakang7/axon/v2/runtime"
)

func envTool(t *testing.T, tools []axon.Tool, name string) axon.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("missing tool %q", name)
	return axon.Tool{}
}

// A slow remote command hands back a job instead of blocking the agent, and
// env_output collects it.
func TestEnvExecSlowCommandBecomesAJob(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	d := &Daemon{Name: "box", Folder: t.TempDir()}
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()
	tools := devicetools.Tools(&client.Envs{Addrs: []string{strings.TrimPrefix(srv.URL, "http://")}})
	old := devicetools.ExecWait
	devicetools.ExecWait = 50 * time.Millisecond
	defer func() { devicetools.ExecWait = old }()

	call := func(tool axon.Tool, args map[string]any) string {
		raw, _ := json.Marshal(args)
		out, err := tool.Fn(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	slow := `python -c "import time; time.sleep(0.4); print('done')"`
	out := call(envTool(t, tools, "env_exec"), map[string]any{"env": "box", "command": slow})
	if !strings.Contains(out, "env_1 still running on box") {
		t.Fatalf("want a job, got %q", out)
	}
	out = call(envTool(t, tools, "env_output"), map[string]any{"job": "env_1", "wait_seconds": 60})
	if !strings.Contains(out, "[box exit 0]") || !strings.Contains(out, "done") {
		t.Fatalf("want the result, got %q", out)
	}

	call(envTool(t, tools, "env_exec"), map[string]any{"env": "box", "command": slow})
	if out := call(envTool(t, tools, "env_output"), map[string]any{"job": "env_2", "stop": true}); !strings.Contains(out, "env_2 stopped") {
		t.Fatalf("want stopped, got %q", out)
	}
	if out := call(envTool(t, tools, "env_exec"), map[string]any{"env": "box", "command": "echo quick"}); !strings.Contains(out, "quick") {
		t.Fatalf("a quick command answers directly, got %q", out)
	}
}

// Nobody knows the id of a job whose env_exec was interrupted, so it must not
// be left running on the other machine.
func TestAnInterruptedEnvExecEndsItsCommand(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	dir := t.TempDir()
	d := &Daemon{Name: "box", Folder: dir}
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()
	tools := devicetools.Tools(&client.Envs{Addrs: []string{strings.TrimPrefix(srv.URL, "http://")}})
	begun, late := filepath.Join(dir, "begun"), filepath.Join(dir, "late")
	raw, _ := json.Marshal(map[string]any{"env": "box", "command": fmt.Sprintf(
		`python -c "import time; open(r'%s','w'); time.sleep(1.5); open(r'%s','w')"`, begun, late)})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(begun); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	if _, err := envTool(t, tools, "env_exec").Fn(ctx, raw); err == nil {
		t.Fatal("the interrupted call reported a result")
	}
	if _, err := os.Stat(begun); err != nil {
		t.Fatal("the command never began")
	}
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(late); err == nil {
		t.Fatal("the command kept running")
	}
	if _, err := envTool(t, tools, "env_output").Fn(context.Background(), json.RawMessage(`{"job":"env_1"}`)); err == nil || !strings.Contains(err.Error(), "no env job") {
		t.Fatalf("a job was left behind: %v", err)
	}
}
