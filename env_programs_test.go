package axon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/env"
)

func TestANamedJobWaitsForAnAgentToComeBack(t *testing.T) {
	folder := t.TempDir()
	project := filepath.Join(folder, "shop")
	if err := os.MkdirAll(filepath.Join(project, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(project, "web", "in.txt"), []byte("the web folder\n"), 0o644)
	d := keepsFolder(t, "lab", "one", folder)
	old, house := httptest.NewServer(d.Handler()), httptest.NewServer(d.House.Handler())
	defer old.Close()
	defer house.Close()
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(old.URL, "http://"))
	u, _ := url.Parse(house.URL)
	port, _ := strconv.Atoi(u.Port())
	agent := func(local string) func(tool string, args map[string]any) (string, error) {
		e := &Envs{Local: local, house: &env.Client{Port: port, Net: &env.Tailnet{
			StatusJSON: func(context.Context) ([]byte, error) { return nil, os.ErrNotExist }}}}
		return func(tool string, args map[string]any) (string, error) {
			raw, _ := json.Marshal(args)
			for _, x := range e.Tools() {
				if x.Name == tool {
					return x.Fn(context.Background(), raw)
				}
			}
			t.Fatalf("no tool %s", tool)
			return "", nil
		}
	}
	command := "cat in.txt; read x; echo \"got $x\"; sleep 300"
	if runtime.GOOS == "windows" {
		command = "Get-Content in.txt; $x = [Console]::In.ReadLine(); \"got $x\"; Start-Sleep 300"
	}
	first := agent(project)
	args := map[string]any{"env": "lab", "command": command, "name": "server", "dir": "web"}
	if out, err := first("env_exec", args); err != nil || !strings.Contains(out, "server on lab: running") {
		t.Fatal(out, err)
	}

	second := agent(project)
	if out, err := second("env_list", nil); err != nil || !strings.Contains(out, "job server on lab (running)") {
		t.Fatal(out, err)
	}
	all, send := "", "hello"
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(all, "got hello") && time.Now().Before(deadline); send = "" {
		out, err := second("env_output", map[string]any{"env": "lab", "job": "server", "send": send, "wait_seconds": 3})
		if err != nil {
			t.Fatal(err)
		}
		all += out
	}
	if !strings.Contains(all, "the web folder") || !strings.Contains(all, "got hello") {
		t.Fatal(all)
	}
	if _, err := second("env_output", map[string]any{"env": "lab", "job": "server", "stop": true}); err != nil {
		t.Fatal(err)
	}
	if out, err := second("env_output", map[string]any{"env": "lab", "job": "server"}); err != nil || !strings.Contains(out, "ended") {
		t.Fatal(out, err)
	}
	// A copy would be gone or stale when the agent comes back.
	if out, err := agent(t.TempDir())("env_exec", args); err == nil || !strings.Contains(err.Error(), "must be in the shared folder") {
		t.Fatal(out, err)
	}
}
