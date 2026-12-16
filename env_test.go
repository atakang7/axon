package axon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvDaemonExecFetchAndAuth(t *testing.T) {
	src := filepath.Join(t.TempDir(), "spec.txt")
	os.WriteFile(src, []byte("hello"), 0o644)
	d := &EnvDaemon{Name: "box", Token: "t0k"}
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	local := t.TempDir()
	e := &Envs{Addrs: []string{addr}, Token: "t0k", Local: local}
	ctx := context.Background()

	all := e.Discover(ctx)
	if len(all) == 0 || all[0].Name != "box" {
		t.Fatalf("discover: %+v", all)
	}
	out, code, err := e.Exec(ctx, "box", "echo hi", t.TempDir(), 10)
	if err != nil || code != 0 || !strings.Contains(out, "hi") {
		t.Fatalf("exec: %q %d %v", out, code, err)
	}
	if _, code, _ = e.Exec(ctx, "box", "exit 3", "", 10); code != 3 {
		t.Fatalf("exit code %d", code)
	}
	n, err := e.Fetch(ctx, "box", src, "docs/spec.txt")
	if got, _ := os.ReadFile(filepath.Join(local, "docs", "spec.txt")); err != nil || n != 5 || string(got) != "hello" {
		t.Fatalf("fetch: %d %v %q", n, err, got)
	}
	bad := &Envs{Addrs: []string{addr}, Token: "wrong"}
	if _, _, err := bad.Exec(ctx, "box", "echo x", "", 5); err == nil {
		t.Fatal("wrong token ran a command")
	}
	tool := e.Tools()[1]
	args, _ := json.Marshal(map[string]any{"env": "box", "command": "echo tool", "dir": t.TempDir()})
	if res, err := tool.Fn(ctx, args); err != nil || !strings.Contains(res, "[box exit 0]") {
		t.Fatalf("tool: %q %v", res, err)
	}
}

func TestServeEnvRefusesNetworkWithoutToken(t *testing.T) {
	if err := ServeEnv(context.Background(), &EnvDaemon{Name: "x"}, "0.0.0.0:0"); err == nil {
		t.Fatal("listened on the network with no token")
	}
}
