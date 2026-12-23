package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// What lands on main ships by itself, but never twice, never as something
// older than what machines already run, and not for changed words alone.
func TestWhatLandsOnMainShipsOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("releases are made on Linux")
	}
	script, err := filepath.Abs("../../scripts/next_version.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	run := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := run("git", args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	commit := func(file string) string {
		t.Helper()
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		old, _ := os.ReadFile(path)
		if err := os.WriteFile(path, append(old, 'x'), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
		git("commit", "-qm", file)
		return git("rev-parse", "HEAD")
	}
	git("init", "-q")
	older := commit("a.go")
	git("tag", "v2.17.9")
	released := commit("a.go")
	git("tag", "v2.17.10")
	git("tag", "v2.17.11-rc1")
	words := commit("README.md")
	words2 := commit("docs/a.txt")
	work := commit("a.go")
	for _, c := range []struct{ what, sha, picked, want string }{
		{"new work", work, "", "tag=v2.17.11"},
		{"the released commit", released, "", "tag="},
		{"an older commit", older, "", "tag="},
		{"changed words", words, "", "tag="},
		{"changed docs", words2, "", "tag="},
		{"a tag picked by hand", older, "v2.17.9", "tag=v2.17.9"},
	} {
		if got, err := run("bash", script, c.sha, c.picked); err != nil || got != c.want {
			t.Errorf("%s: %q %v, want %q", c.what, got, err, c.want)
		}
	}
	if got, err := run("bash", script, work, "main"); err == nil {
		t.Errorf("a branch was released as %q", got)
	}
}
