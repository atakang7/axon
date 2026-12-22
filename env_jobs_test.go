package axon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A slow remote command hands back a job instead of blocking the agent, and
// env_output collects it.
func TestEnvExecSlowCommandBecomesAJob(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	d := &EnvDaemon{Name: "box", Folder: t.TempDir()}
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()
	e := &Envs{Addrs: []string{strings.TrimPrefix(srv.URL, "http://")}}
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
	out := call(e.execTool(), map[string]any{"env": "box", "command": slow})
	if !strings.Contains(out, "env_1 still running on box") {
		t.Fatalf("want a job, got %q", out)
	}
	out = call(e.outputTool(), map[string]any{"job": "env_1", "wait_seconds": 60})
	if !strings.Contains(out, "[box exit 0]") || !strings.Contains(out, "done") {
		t.Fatalf("want the result, got %q", out)
	}

	call(e.execTool(), map[string]any{"env": "box", "command": slow})
	if out := call(e.outputTool(), map[string]any{"job": "env_2", "stop": true}); !strings.Contains(out, "env_2 stopped") {
		t.Fatalf("want stopped, got %q", out)
	}
	if out := call(e.execTool(), map[string]any{"env": "box", "command": "echo quick"}); !strings.Contains(out, "quick") {
		t.Fatalf("a quick command answers directly, got %q", out)
	}
}
