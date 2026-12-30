package axon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitCheckpointSaveAndRestore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "test@axon.local")
	run("config", "user.name", "Axon Test")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n// v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "main.go")
	run("commit", "-m", "init")

	ws := &Session{Cwd: dir}
	tool := GitCheckpointTool(ws)

	out, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{"action": "save", "label": "clean"}))
	if err != nil || !strings.Contains(out, "cp-1") {
		t.Fatalf("save failed: out=%q err=%v", out, err)
	}

	// Mutate tracked file and add a new untracked file.
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n// broken v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	newFile := filepath.Join(dir, "scratch_junk.go")
	if err := os.WriteFile(newFile, []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	listOut, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{"action": "list"}))
	if err != nil || !strings.Contains(listOut, "cp-1") {
		t.Fatalf("list failed: out=%q err=%v", listOut, err)
	}

	restOut, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{"action": "restore"}))
	if err != nil || !strings.Contains(restOut, "restored checkpoint cp-1") {
		t.Fatalf("restore failed: out=%q err=%v", restOut, err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(got), "\r\n", "\n") != "package main\n// v1\n" {
		t.Fatalf("expected main.go restored to v1, got %q", string(got))
	}
	if _, err := os.Stat(newFile); !os.IsNotExist(err) {
		t.Fatalf("expected new untracked file to be removed on restore")
	}
}
