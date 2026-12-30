package persona

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ProjectInfo summarizes one discovered local repository/project in the user's
// workspace roots (e.g. ~/projects/*) without coupling to root axon internals.
type ProjectInfo struct {
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Branch    string    `json:"branch,omitempty"`
	Stack     []string  `json:"stack,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ProjectMap caches a fast, non-blocking scan of the user's project directories.
type ProjectMap struct {
	roots []string
	ttl   time.Duration

	mu       sync.Mutex
	cachedAt time.Time
	projects []ProjectInfo
}

// NewProjectMap creates a workspace indexer scanning roots (default ~/projects).
func NewProjectMap(roots ...string) *ProjectMap {
	var clean []string
	for _, r := range roots {
		if strings.TrimSpace(r) != "" {
			clean = append(clean, r)
		}
	}
	if len(clean) == 0 {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			clean = append(clean, filepath.Join(home, "projects"))
		}
	}
	return &ProjectMap{roots: clean, ttl: 45 * time.Second}
}

// List returns discovered projects sorted most-recently-active first.
func (pm *ProjectMap) List() []ProjectInfo {
	pm.mu.Lock()
	if time.Since(pm.cachedAt) < pm.ttl && len(pm.projects) > 0 {
		cp := append([]ProjectInfo(nil), pm.projects...)
		pm.mu.Unlock()
		return cp
	}
	pm.mu.Unlock()

	found := pm.scan()
	pm.mu.Lock()
	pm.projects = found
	pm.cachedAt = time.Now()
	pm.mu.Unlock()
	return append([]ProjectInfo(nil), found...)
}

// FormatCompact renders the top N most recently active projects for prompt grounding.
func (pm *ProjectMap) FormatCompact(maxItems int) string {
	if maxItems <= 0 {
		maxItems = 8
	}
	list := pm.List()
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Known local projects on this PC:\n")
	limit := len(list)
	if limit > maxItems {
		limit = maxItems
	}
	for _, p := range list[:limit] {
		fmt.Fprintf(&b, "- %s (%s", p.Name, p.Path)
		if p.Branch != "" {
			fmt.Fprintf(&b, ", branch %s", p.Branch)
		}
		if len(p.Stack) > 0 {
			fmt.Fprintf(&b, ", %s", strings.Join(p.Stack, "/"))
		}
		b.WriteString(")\n")
	}
	if len(list) > limit {
		fmt.Fprintf(&b, "  (+%d more via list_projects)\n", len(list)-limit)
	}
	b.WriteByte('\n')
	return b.String()
}

func (pm *ProjectMap) scan() []ProjectInfo {
	seen := map[string]bool{}
	var out []ProjectInfo
	for _, root := range pm.roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			full := filepath.Join(root, e.Name())
			if seen[full] {
				continue
			}
			seen[full] = true
			info, _ := e.Info()
			mod := time.Time{}
			if info != nil {
				mod = info.ModTime()
			}
			branch, gitTime := readGitBranchAndTime(full)
			if gitTime.After(mod) {
				mod = gitTime
			}
			out = append(out, ProjectInfo{
				Name:      e.Name(),
				Path:      full,
				Branch:    branch,
				Stack:     detectStack(full),
				UpdatedAt: mod,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func readGitBranchAndTime(dir string) (string, time.Time) {
	headPath := filepath.Join(dir, ".git", "HEAD")
	st, err := os.Stat(headPath)
	if err != nil {
		return "", time.Time{}
	}
	mt := st.ModTime()
	if idxSt, err := os.Stat(filepath.Join(dir, ".git", "index")); err == nil && idxSt.ModTime().After(mt) {
		mt = idxSt.ModTime()
	}
	b, err := os.ReadFile(headPath)
	if err != nil {
		return "", mt
	}
	s := strings.TrimSpace(string(b))
	if ref, ok := strings.CutPrefix(s, "ref: refs/heads/"); ok {
		return ref, mt
	}
	if len(s) >= 7 {
		return s[:7], mt
	}
	return "", mt
}

func detectStack(dir string) []string {
	var stack []string
	probes := []struct {
		file  string
		label string
	}{
		{"go.mod", "Go"},
		{"package.json", "Node/TS"},
		{"pyproject.toml", "Python"},
		{"requirements.txt", "Python"},
		{"Cargo.toml", "Rust"},
	}
	for _, pr := range probes {
		if _, err := os.Stat(filepath.Join(dir, pr.file)); err == nil {
			stack = append(stack, pr.label)
		}
	}
	return stack
}
