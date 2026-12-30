package env

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/env/mirror"
	axon "github.com/atakang7/axon/v2/runtime"
)

// A command on another machine sees the project's files, and what it writes
// or removes comes back; per-machine folders stay where they are.
func TestEnvExecSharesProjectFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	d := &Daemon{Name: "box"}
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()
	local := t.TempDir()
	os.WriteFile(filepath.Join(local, "in.txt"), []byte("from here"), 0o644)
	os.WriteFile(filepath.Join(local, "old.txt"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(local, "node_modules", "m"), 0o755)
	os.WriteFile(filepath.Join(local, "node_modules", "m", "a.js"), []byte("skip"), 0o644)
	e := &axon.Envs{Addrs: []string{strings.TrimPrefix(srv.URL, "http://")}, Local: local}

	cmd := "cat in.txt && echo made > out.txt && rm old.txt"
	if runtime.GOOS == "windows" {
		cmd = "Get-Content in.txt; Set-Content -NoNewline -Path out.txt -Value made; Remove-Item old.txt"
	}
	out, code, err := e.Exec(context.Background(), "box", cmd, "", 30)
	if err != nil || code != 0 || !strings.Contains(out, "from here") {
		t.Fatalf("exec: %q %d %v", out, code, err)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "out.txt")); !strings.HasPrefix(string(got), "made") {
		ents, _ := os.ReadDir(local)
		r, _ := mirror.Root(mirror.WorkspaceID(local))
		rents, _ := os.ReadDir(r)
		t.Fatalf("out.txt not back: %q out=%q local=%v remote=%v", got, out, ents, rents)
	}
	if _, err := os.Stat(filepath.Join(local, "old.txt")); !os.IsNotExist(err) {
		t.Fatal("old.txt should be gone")
	}
	root, _ := mirror.Root(mirror.WorkspaceID(local))
	if _, err := os.Stat(filepath.Join(root, "node_modules")); !os.IsNotExist(err) {
		t.Fatal("node_modules copied")
	}
	// A second command sends nothing new and still sees the file.
	if out, _, _ := e.Exec(context.Background(), "box", "cat out.txt", "", 30); !strings.Contains(out, "made") {
		t.Fatalf("second exec: %q", out)
	}
	if _, err := mirror.SafeJoin(root, "../evil"); err == nil {
		t.Fatal("escape allowed")
	}
}
