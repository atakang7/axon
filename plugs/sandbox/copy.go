package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Copy is an agent's own clone of a Git project, so that two agents never
// write in the same folder. Git brings the work home as a branch.
type Copy struct {
	Dir    string
	Branch string

	project string
	start   string
	// Said, when set, is told where the work went.
	Said func(string)
}

// NewCopy clones the last commit of project into a folder under base. What is
// not committed stays behind.
func NewCopy(project, base, agent string) (*Copy, error) {
	root, err := git(project, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("sandbox.copy needs a Git project: %w", err)
	}
	start, err := git(root, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("sandbox.copy needs a first commit: %w", err)
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(base, filepath.Base(root)+"-"+sanitizeName(agent)+"-")
	if err != nil {
		return nil, err
	}
	// A full clone, not a worktree: a worktree writes in the project's .git.
	if _, err := git(base, nil, "clone", "--quiet", "--no-hardlinks", root, dir); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	id := strings.TrimPrefix(filepath.Base(dir), filepath.Base(root)+"-")
	return &Copy{Dir: dir, Branch: "axon/" + id, project: root, start: start}, nil
}

// finish commits what is left, inside the room since the copy's Git settings
// are the agent's, and fetches it into the project as a branch. The copy is
// deleted only when nothing in it can be lost.
func (c *Copy) finish(enclose func(*exec.Cmd) error) error {
	kept := func(err error) error { return fmt.Errorf("the work is still in %s: %w", c.Dir, err) }
	status, err := git(c.Dir, enclose, "status", "--porcelain")
	if err != nil {
		return kept(err)
	}
	if status != "" {
		if _, err := git(c.Dir, enclose, "add", "-A"); err != nil {
			return kept(err)
		}
		if _, err := git(c.Dir, enclose, "-c", "user.name=Axon", "-c", "user.email=axon@localhost",
			"commit", "--quiet", "--no-verify", "-m", "Work the agent had not committed"); err != nil {
			return kept(err)
		}
	}
	head, err := git(c.Dir, enclose, "rev-parse", "HEAD")
	if err != nil {
		return kept(err)
	}
	if head != c.start {
		if _, err := git(c.project, nil, "fetch", "--quiet", "--no-tags", c.Dir, "HEAD:refs/heads/"+c.Branch); err != nil {
			return kept(err)
		}
		if c.Said != nil {
			c.Said("the work is on branch " + c.Branch)
		}
	}
	return os.RemoveAll(c.Dir)
}

func git(dir string, enclose func(*exec.Cmd) error, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if enclose != nil {
		if err := enclose(cmd); err != nil {
			return "", err
		}
	}
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			err = fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(ee.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func sanitizeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return -1
	}, s)
	if s == "" {
		return "agent"
	}
	return s
}
