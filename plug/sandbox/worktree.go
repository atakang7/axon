package sandbox

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// PrepareCopy gives one agent its own isolated local working copy of
// projectDir so two agents on one project never write in the same folder.
// For git repositories it creates a detached git worktree; otherwise it copies
// the directory tree. The returned cleanup removes the copy.
func PrepareCopy(projectDir, baseCopiesDir, agentID string) (dir string, cleanup func(), err error) {
	abs, err := filepath.Abs(projectDir)
	if err != nil {
		return "", nil, err
	}
	if baseCopiesDir == "" {
		baseCopiesDir = filepath.Join(os.TempDir(), "axon-copies")
	}
	safeID := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, agentID)
	if safeID == "" {
		safeID = "agent"
	}
	dir = filepath.Join(baseCopiesDir, filepath.Base(abs)+"-"+safeID)
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", nil, err
	}

	if _, statErr := os.Stat(filepath.Join(abs, ".git")); statErr == nil {
		if gitBin, lookErr := exec.LookPath("git"); lookErr == nil {
			cmd := exec.Command(gitBin, "-C", abs, "worktree", "add", "--detach", dir)
			if out, werr := cmd.CombinedOutput(); werr == nil {
				return dir, func() {
					_ = exec.Command(gitBin, "-C", abs, "worktree", "remove", "--force", dir).Run()
					_ = os.RemoveAll(dir)
				}, nil
			} else if strings.Contains(string(out), "already checked out") || len(out) > 0 {
				// Fall through to plain copy if repo has no commits yet.
			}
		}
	}

	if err := copyDir(abs, dir); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, fmt.Errorf("sandbox: copy project: %w", err)
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}
