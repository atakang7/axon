package records

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// GitSink stores records in a git repo: each Put commits and pushes one file.
// URL is anything git can push to; credentials are git's concern.
type GitSink struct {
	URL   string
	Cache string // working clone; defaults to a per-URL folder in the temp dir
}

func (s GitSink) dir() string {
	if s.Cache != "" {
		return s.Cache
	}
	h := sha1.Sum([]byte(s.URL))
	return filepath.Join(os.TempDir(), "axon-sink-"+hex.EncodeToString(h[:6]))
}

// gitEnv never prompts, and signs GitHub requests with GITHUB_TOKEN or GH_TOKEN when one is set:
// a server (the lab pod) has a token but no credential helper, so its pushes failed unseen.
func gitEnv() []string {
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	if token == "" {
		return env
	}
	auth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	return append(env, "GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic "+auth)
}

func (s GitSink) git(ctx context.Context, args ...string) error {
	c := exec.CommandContext(ctx, "git", append([]string{"-C", s.dir()}, args...)...)
	c.Env = gitEnv()
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// sync makes the clone current, cloning it the first time.
func (s GitSink) sync(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(s.dir(), ".git")); err != nil {
		os.RemoveAll(s.dir())
		clone := exec.CommandContext(ctx, "git", "clone", "-q", "--depth", "1", s.URL, s.dir())
		clone.Env = gitEnv()
		if out, err := clone.CombinedOutput(); err != nil {
			return fmt.Errorf("git clone: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	// fetch + reset, not pull: a sink only adds files and pushes each one at once, so the remote is
	// always the truth. pull --rebase would replay a stale clone's old tree after the repo's history
	// was rewritten, bringing deleted data back.
	if err := s.git(ctx, "fetch", "-q", "--depth", "1", "origin", "HEAD"); err != nil {
		return err
	}
	return s.git(ctx, "reset", "-q", "--hard", "FETCH_HEAD")
}

func (s GitSink) Put(ctx context.Context, name string, data []byte) error {
	return s.PutAll(ctx, map[string][]byte{name: data})
}

// PutAll commits files in one commit and pushes it. It pushes from the clone
// as it is and fetches only when the push is rejected, so the usual write is
// one push, not a fetch and a push.
func (s GitSink) PutAll(ctx context.Context, files map[string][]byte) error {
	if _, err := os.Stat(filepath.Join(s.dir(), ".git")); err != nil {
		if err := s.sync(ctx); err != nil {
			return err
		}
	}
	var err error
	for i := 0; i < 3; i++ {
		if i > 0 {
			if err := s.sync(ctx); err != nil {
				return err
			}
		}
		var changed bool
		if changed, err = s.commit(ctx, files); err != nil || !changed {
			return err
		}
		if err = s.git(ctx, "push", "-q", "origin", "HEAD"); err == nil {
			return nil
		}
	}
	return err
}

func (s GitSink) commit(ctx context.Context, files map[string][]byte) (bool, error) {
	names := make([]string, 0, len(files))
	for name, data := range files {
		if err := (FSSink{Root: s.dir()}).Put(ctx, name, data); err != nil {
			return false, err
		}
		names = append(names, name)
	}
	if err := s.git(ctx, append([]string{"add", "--"}, names...)...); err != nil {
		return false, err
	}
	if s.git(ctx, "diff", "--cached", "--quiet") == nil {
		return false, nil // unchanged
	}
	return true, s.git(ctx, "-c", "user.name=axon", "-c", "user.email=axon@localhost", "commit", "-qm", strings.Join(names, " ")+" [skip ci]")
}

// Get reads from the clone as of the last sync (List syncs).
func (s GitSink) Get(ctx context.Context, name string) ([]byte, error) {
	return FSSink{Root: s.dir()}.Get(ctx, name)
}

func (s GitSink) List(ctx context.Context, prefix string) ([]string, error) {
	if err := s.sync(ctx); err != nil {
		return nil, err
	}
	all, err := FSSink{Root: s.dir()}.List(ctx, prefix)
	out := all[:0]
	for _, n := range all {
		if !strings.HasPrefix(n, ".git/") {
			out = append(out, n)
		}
	}
	return out, err
}
