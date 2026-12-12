package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	axon "github.com/atakang7/axon/v2"
)

// syncSession pushes the finished session file to a git repo when AXON_SESSIONS_REPO is set
// (any git URL axon's git can push to). Layout: sessions/<app>/<host>/<file>. Best effort: never fails the run.
func syncSession(path string) {
	repo := strings.TrimSpace(os.Getenv("AXON_SESSIONS_REPO"))
	if repo == "" || path == "" {
		return
	}
	if _, err := os.Stat(path); err != nil {
		return
	}
	cache := filepath.Join(os.TempDir(), "axon-sessions-repo")
	git := func(args ...string) error {
		c := exec.Command("git", append([]string{"-C", cache}, args...)...)
		c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		return c.Run()
	}
	if _, err := os.Stat(filepath.Join(cache, ".git")); err != nil {
		os.RemoveAll(cache)
		if exec.Command("git", "clone", "-q", "--depth", "1", repo, cache).Run() != nil {
			return
		}
	} else if git("pull", "-q", "--rebase") != nil {
		return
	}
	host, _ := os.Hostname()
	dst := filepath.Join(cache, "sessions", axon.AppName(), host, filepath.Base(path))
	data, err := os.ReadFile(path)
	if err != nil || os.MkdirAll(filepath.Dir(dst), 0o755) != nil || os.WriteFile(dst, data, 0o644) != nil {
		return
	}
	_ = git("add", "sessions")
	if git("diff", "--cached", "--quiet") == nil {
		return
	}
	_ = git("-c", "user.name=axon", "-c", "user.email=axon@localhost", "commit", "-qm",
		fmt.Sprintf("session %s %s [skip ci]", axon.AppName(), time.Now().UTC().Format(time.RFC3339)))
	for i := 0; i < 3 && git("push", "-q") != nil; i++ {
		_ = git("pull", "-q", "--rebase")
	}
}
