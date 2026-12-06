package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type gitSnap struct {
	ID        string
	Label     string
	Tree      string
	Untracked map[string]bool
	CreatedAt time.Time
}

type gitCheckpointStore struct {
	mu    sync.Mutex
	snaps []gitSnap
}

const gitCheckpointDesc = `Save or restore lightweight git working-tree checkpoints without touching commits, branches, or git stash.
Use action="save" before risky multi-file refactors, action="list" to inspect saved checkpoints, and action="restore" to snap back cleanly if edits break the build or tests.`

// GitCheckpointTool creates and restores zero-pollution git tree snapshots of
// the working directory so multi-file edits can be undone in one step.
func GitCheckpointTool(ws Workspace) Tool {
	store := &gitCheckpointStore{}
	return Tool{
		Name:        "git_checkpoint",
		Description: gitCheckpointDesc,
		Schema: obj("object", props{
			"action": enumSchema("save | restore | list", "save", "restore", "list"),
			"label":  strSchema("Optional short label when action=save (e.g. 'before parser refactor')."),
			"id":     strSchema("Optional checkpoint ID when action=restore (defaults to most recent)."),
		}, []string{"action"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Action string `json:"action"`
				Label  string `json:"label"`
				ID     string `json:"id"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", fmt.Errorf("git_checkpoint: invalid args: %w", err)
			}
			dir := ws.Dir()
			if dir == "" {
				dir = "."
			}
			root, err := gitTopLevel(ctx, dir)
			if err != nil {
				return "", fmt.Errorf("git_checkpoint: workspace is not a git repository")
			}

			switch strings.ToLower(strings.TrimSpace(p.Action)) {
			case "save":
				snap, err := saveGitSnap(ctx, root, store, p.Label)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("saved checkpoint %s (tree %s) label=%q", snap.ID, snap.Tree[:10], snap.Label), nil

			case "list":
				store.mu.Lock()
				defer store.mu.Unlock()
				if len(store.snaps) == 0 {
					return "no git checkpoints saved in this session", nil
				}
				var b strings.Builder
				for _, s := range store.snaps {
					fmt.Fprintf(&b, "%s  tree=%s  %s  %s\n", s.ID, s.Tree[:10], s.CreatedAt.Format("15:04:05"), s.Label)
				}
				return strings.TrimRight(b.String(), "\n"), nil

			case "restore":
				snap, err := pickGitSnap(store, p.ID)
				if err != nil {
					return "", err
				}
				removed, err := restoreGitSnap(ctx, root, snap)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("restored checkpoint %s (tree %s, label=%q, removed %d new untracked file(s))", snap.ID, snap.Tree[:10], snap.Label, removed), nil

			default:
				return "", fmt.Errorf("git_checkpoint: unknown action %q (use save, restore, or list)", p.Action)
			}
		},
	}
}

func gitTopLevel(ctx context.Context, dir string) (string, error) {
	out, err := runGit(ctx, dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func saveGitSnap(ctx context.Context, root string, store *gitCheckpointStore, label string) (gitSnap, error) {
	tmpIdx, err := os.CreateTemp("", "axon-git-idx-*")
	if err != nil {
		return gitSnap{}, err
	}
	idxPath := tmpIdx.Name()
	tmpIdx.Close()
	_ = os.Remove(idxPath) // git expects a non-existent or valid index file
	defer os.Remove(idxPath)

	env := append(os.Environ(), "GIT_INDEX_FILE="+idxPath)
	// Seed temporary index from HEAD if present, then stage working tree (tracked + untracked).
	_, _ = runGit(ctx, root, env, "read-tree", "HEAD")
	if _, err := runGit(ctx, root, env, "add", "-A"); err != nil {
		return gitSnap{}, fmt.Errorf("git_checkpoint save: %w", err)
	}
	tree, err := runGit(ctx, root, env, "write-tree")
	if err != nil {
		return gitSnap{}, fmt.Errorf("git_checkpoint write-tree: %w", err)
	}
	untracked, _ := listUntrackedFiles(ctx, root)

	store.mu.Lock()
	defer store.mu.Unlock()
	id := fmt.Sprintf("cp-%d", len(store.snaps)+1)
	snap := gitSnap{
		ID:        id,
		Label:     strings.TrimSpace(label),
		Tree:      strings.TrimSpace(tree),
		Untracked: untracked,
		CreatedAt: time.Now(),
	}
	store.snaps = append(store.snaps, snap)
	return snap, nil
}

func pickGitSnap(store *gitCheckpointStore, id string) (gitSnap, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.snaps) == 0 {
		return gitSnap{}, fmt.Errorf("git_checkpoint restore: no checkpoints saved yet")
	}
	if strings.TrimSpace(id) == "" {
		return store.snaps[len(store.snaps)-1], nil
	}
	for i := len(store.snaps) - 1; i >= 0; i-- {
		if store.snaps[i].ID == id {
			return store.snaps[i], nil
		}
	}
	return gitSnap{}, fmt.Errorf("git_checkpoint restore: checkpoint %q not found", id)
}

func restoreGitSnap(ctx context.Context, root string, snap gitSnap) (int, error) {
	// Checkout all files from the snapshot tree into the working tree without
	// moving HEAD or polluting the user's index.
	tmpIdx, err := os.CreateTemp("", "axon-git-restore-*")
	if err != nil {
		return 0, err
	}
	idxPath := tmpIdx.Name()
	tmpIdx.Close()
	_ = os.Remove(idxPath)
	defer os.Remove(idxPath)

	env := append(os.Environ(), "GIT_INDEX_FILE="+idxPath)
	if _, err := runGit(ctx, root, env, "read-tree", snap.Tree); err != nil {
		return 0, fmt.Errorf("git_checkpoint restore read-tree: %w", err)
	}
	if _, err := runGit(ctx, root, env, "checkout-index", "-a", "-f"); err != nil {
		return 0, fmt.Errorf("git_checkpoint restore checkout: %w", err)
	}

	// Remove untracked files created after the checkpoint was saved.
	nowUntracked, _ := listUntrackedFiles(ctx, root)
	removed := 0
	for rel := range nowUntracked {
		if snap.Untracked[rel] {
			continue
		}
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			removed++
		}
	}
	return removed, nil
}

func listUntrackedFiles(ctx context.Context, root string) (map[string]bool, error) {
	out, err := runGit(ctx, root, nil, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	res := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			res[line] = true
		}
	}
	return res, nil
}

func runGit(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
