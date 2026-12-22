// Package fleet unifies Axon's stateful multi-machine ControlPlane + WorkCard
// board with a Universal Code-Session Bridge capable of discovering, inspecting,
// and messaging interactive Axon TUIs, external CLI coding agents (Claude Code,
// Codex), and active local git worktrees.
package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/proctree"
)

// CodeSession represents one live or recently active coding session / workspace
// discovered on this machine outside managed ControlPlane workers.
type CodeSession struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"` // "axon_tui", "claude_code", "codex", "git_worktree"
	Name       string    `json:"name"`
	PID        int       `json:"pid,omitempty"`
	Cwd        string    `json:"cwd"`
	Branch     string    `json:"branch,omitempty"`
	Status     string    `json:"status"` // "active", "dirty", "clean", "recent"
	Topic      string    `json:"topic,omitempty"`
	DirtyFiles int       `json:"dirty_files,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// SessionInspection provides deep on-demand visibility into any project or
// code session (git branch, uncommitted changes, recent commits, handoff notes).
type SessionInspection struct {
	Project       string   `json:"project"`
	Cwd           string   `json:"cwd"`
	Branch        string   `json:"branch,omitempty"`
	GitStatus     string   `json:"git_status,omitempty"`
	DiffStat      string   `json:"diff_stat,omitempty"`
	RecentCommits string   `json:"recent_commits,omitempty"`
	AvailableCLIs []string `json:"available_clis,omitempty"`
}

// SessionBridge discovers, inspects, and communicates with interactive Axon
// terminals, external coding agents (Claude Code, Codex), and git repos.
type SessionBridge struct {
	DaemonURL    string   // e.g. http://127.0.0.1:19336
	VoiceDir     string   // e.g. ~/.config/axon/voice
	ProjectRoots []string // e.g. [~/projects]
	HTTP         *http.Client
	// Alive, if set, tells a running terminal from one that ended without
	// saying so.
	Alive func(pid int) bool
}

// NewSessionBridge constructs a bridge for this machine's live code sessions.
func NewSessionBridge(daemonURL, voiceDir string, projectRoots ...string) *SessionBridge {
	if len(projectRoots) == 0 {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			projectRoots = []string{filepath.Join(home, "projects")}
		}
	}
	return &SessionBridge{
		DaemonURL:    strings.TrimRight(daemonURL, "/"),
		VoiceDir:     voiceDir,
		ProjectRoots: projectRoots,
		HTTP:         &http.Client{Timeout: 2 * time.Second},
	}
}

// List discovers interactive Axon TUIs, recent Claude/Codex sessions, and active
// git workspaces touched recently.
func (sb *SessionBridge) List(ctx context.Context) []CodeSession {
	var out []CodeSession
	seen := map[string]bool{}
	add := func(cs CodeSession) {
		key := cs.Kind + ":" + cs.ID + ":" + cs.Cwd
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, cs)
	}

	// 1. Live interactive Axon TUI agents registered on GET /agents.
	if sb.DaemonURL != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, sb.DaemonURL+"/agents", nil)
		if err == nil {
			if resp, err := sb.client().Do(req); err == nil {
				var cards []struct {
					ID            string    `json:"id"`
					PID           int       `json:"pid"`
					Name          string    `json:"name"`
					Cwd           string    `json:"cwd"`
					State         string    `json:"state"`
					Topic         string    `json:"topic"`
					LastUserInput string    `json:"last_user_input"`
					UpdatedAt     time.Time `json:"updated_at"`
				}
				_ = json.NewDecoder(resp.Body).Decode(&cards)
				resp.Body.Close()
				for _, c := range cards {
					if strings.Contains(c.ID, ":w") {
						continue // already shown in fleet_agents
					}
					id := c.ID
					if id == "" && c.PID > 0 {
						id = fmt.Sprintf("tui-%d", c.PID)
					}
					topic := c.Topic
					if topic == "" {
						topic = c.LastUserInput
					}
					name := c.Name
					if name == "" && c.Cwd != "" {
						name = filepath.Base(c.Cwd)
					}
					st := c.State
					if st == "" {
						st = "active"
					}
					add(CodeSession{
						ID:        id,
						Kind:      "axon_tui",
						Name:      name,
						PID:       c.PID,
						Cwd:       c.Cwd,
						Status:    st,
						Topic:     topic,
						UpdatedAt: c.UpdatedAt,
					})
				}
			}
		}
	}

	// 2. Local voice presence files (<pid>.json) for standalone Axon TUIs.
	if sb.VoiceDir != "" {
		files, _ := filepath.Glob(filepath.Join(sb.VoiceDir, "*.json"))
		for _, f := range files {
			base := filepath.Base(f)
			if strings.HasSuffix(base, ".in.json") || base == "memory.json" || base == "profile.json" || base == "prefs.json" || base == "providers.json" || base == "conversation.json" {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			var p struct {
				PID   int    `json:"pid"`
				Cwd   string `json:"cwd"`
				Topic string `json:"topic"`
				Busy  bool   `json:"busy"`
			}
			if json.Unmarshal(b, &p) != nil || p.PID <= 0 || (sb.Alive != nil && !sb.Alive(p.PID)) {
				continue
			}
			st := "idle"
			if p.Busy {
				st = "working"
			}
			fi, _ := os.Stat(f)
			mt := time.Now()
			if fi != nil {
				mt = fi.ModTime()
			}
			add(CodeSession{
				ID:        fmt.Sprintf("tui-%d", p.PID),
				Kind:      "axon_tui",
				Name:      filepath.Base(p.Cwd),
				PID:       p.PID,
				Cwd:       p.Cwd,
				Status:    st,
				Topic:     p.Topic,
				UpdatedAt: mt,
			})
		}
	}

	// 3. Recent external agent sessions (~/.claude/projects & ~/.codex/sessions) + active git worktrees.
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if entries, err := os.ReadDir(filepath.Join(home, ".claude", "projects")); err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				info, _ := e.Info()
				if info != nil && time.Since(info.ModTime()) < 48*time.Hour {
					add(CodeSession{
						ID:        "claude:" + e.Name(),
						Kind:      "claude_code",
						Name:      e.Name(),
						Cwd:       filepath.Join(home, ".claude", "projects", e.Name()),
						Status:    "recent",
						UpdatedAt: info.ModTime(),
					})
				}
			}
		}
	}

	for _, root := range sb.ProjectRoots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			dir := filepath.Join(root, e.Name())
			headPath := filepath.Join(dir, ".git", "HEAD")
			hst, err := os.Stat(headPath)
			if err != nil {
				continue
			}
			mt := hst.ModTime()
			if ist, err := os.Stat(filepath.Join(dir, ".git", "index")); err == nil && ist.ModTime().After(mt) {
				mt = ist.ModTime()
			}
			// Include repos touched in the last 72 hours (up to 12).
			if time.Since(mt) > 72*time.Hour && len(out) >= 10 {
				continue
			}
			branch := readBranch(headPath)
			add(CodeSession{
				ID:        "repo:" + e.Name(),
				Kind:      "git_worktree",
				Name:      e.Name(),
				Cwd:       dir,
				Branch:    branch,
				Status:    "active",
				UpdatedAt: mt,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

// Inspect checks git branch, dirty files, diff stat, and recent commits for a
// project name or folder path.
func (sb *SessionBridge) Inspect(ctx context.Context, projectOrPath string) (SessionInspection, error) {
	dir, name, err := sb.resolveDir(projectOrPath)
	if err != nil {
		return SessionInspection{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	out := SessionInspection{
		Project:       name,
		Cwd:           dir,
		Branch:        readBranch(filepath.Join(dir, ".git", "HEAD")),
		GitStatus:     runGit(cctx, dir, "status", "--short"),
		DiffStat:      runGit(cctx, dir, "diff", "--stat"),
		RecentCommits: runGit(cctx, dir, "log", "-n", "4", "--oneline"),
	}
	for _, bin := range []string{"axon", "claude", "codex", "git"} {
		if _, err := exec.LookPath(bin); err == nil {
			out.AvailableCLIs = append(out.AvailableCLIs, bin)
		}
	}
	return out, nil
}

// Message sends an instruction to an interactive Axon TUI (via <pid>.in.json),
// invokes an external coding CLI turn ("claude" / "codex" when requested and
// installed), or writes a structured .axon-handoff.md into the workspace.
func (sb *SessionBridge) Message(ctx context.Context, target, prompt, driver string) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", errors.New("prompt is required")
	}

	// 1. Direct interactive Axon TUI inbox delivery (tui-<pid> or numeric PID).
	if pid := parseTUIPID(target); pid > 0 && sb.VoiceDir != "" {
		if sb.Alive != nil && !sb.Alive(pid) {
			return "", errors.New("that terminal is closed, so nobody got the message")
		}
		inPath := filepath.Join(sb.VoiceDir, strconv.Itoa(pid)+".in.json")
		payload, _ := json.Marshal(map[string]string{"text": prompt})
		if err := os.MkdirAll(sb.VoiceDir, 0o700); err != nil {
			return "", err
		}
		octx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if err := atomicfile.Offer(octx, inPath, payload, 0o600); err != nil {
			return "", err
		}
		return fmt.Sprintf(`{"delivered":"axon_tui_inbox","pid":%d}`, pid), nil
	}

	dir, name, err := sb.resolveDir(target)
	if err != nil {
		return "", err
	}

	// 2. External CLI turn when driver == "claude" or "codex" and binary exists.
	oneShot := map[string][]string{"claude": {"-p", prompt}, "codex": {"exec", prompt}}
	cli := strings.ToLower(strings.TrimSpace(driver))
	if args := oneShot[cli]; args != nil {
		bin, err := exec.LookPath(cli)
		if err != nil {
			return "", fmt.Errorf("%s is not installed on this computer, so nobody got the message", cli)
		}
		reply, err := askCLI(ctx, bin, dir, args)
		if err != nil {
			return "", fmt.Errorf("%s CLI failed: %w", cli, err)
		}
		b, _ := json.Marshal(map[string]string{"delivered": cli + "_cli", "project": name, "reply": reply})
		return string(b), nil
	}

	// 3. Universal workspace handoff note (.axon-handoff.md) readable by any IDE/agent session.
	handoffPath := filepath.Join(dir, ".axon-handoff.md")
	note := fmt.Sprintf("# Axon Voice Handoff (%s)\n\n%s\n", time.Now().Format(time.RFC3339), prompt)
	if err := os.WriteFile(handoffPath, []byte(note), 0o644); err != nil {
		return "", err
	}
	b, _ := json.Marshal(map[string]string{"delivered": "workspace_handoff", "project": name, "path": handoffPath,
		"note": "nobody has read this yet: it waits for the next one who works there"})
	return string(b), nil
}

// askCLI runs one turn of a coding CLI in dir and returns what it said.
func askCLI(ctx context.Context, bin, dir string, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := proctree.Command(ctx, bin, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	reply := strings.TrimSpace(string(out))
	if len(reply) > 3000 {
		reply = strings.ToValidUTF8(reply[:3000], "") + "…"
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return "", fmt.Errorf("%w (%s)", err, reply)
	}
	return reply, nil
}

func (sb *SessionBridge) resolveDir(query string) (string, string, error) {
	q := strings.TrimSpace(query)
	q = strings.TrimPrefix(q, "repo:")
	if q == "" {
		return "", "", errors.New("project name or folder path is required")
	}
	if st, err := os.Stat(q); err == nil && st.IsDir() {
		return q, filepath.Base(q), nil
	}
	for _, root := range sb.ProjectRoots {
		cand := filepath.Join(root, q)
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand, filepath.Base(cand), nil
		}
		// Fuzzy case-insensitive match.
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if e.IsDir() && strings.EqualFold(e.Name(), q) {
				full := filepath.Join(root, e.Name())
				return full, e.Name(), nil
			}
		}
	}
	return "", "", fmt.Errorf("project or directory %q not found", query)
}

func (sb *SessionBridge) client() *http.Client {
	if sb.HTTP != nil {
		return sb.HTTP
	}
	return http.DefaultClient
}

func parseTUIPID(target string) int {
	t := strings.TrimSpace(target)
	t = strings.TrimPrefix(t, "tui-")
	pid, err := strconv.Atoi(t)
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func readBranch(headPath string) string {
	b, err := os.ReadFile(headPath)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(b))
	if ref, ok := strings.CutPrefix(s, "ref: refs/heads/"); ok {
		return ref
	}
	if len(s) >= 7 {
		return s[:7]
	}
	return ""
}

func runGit(ctx context.Context, dir string, args ...string) string {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(out))
	if len(s) > 2000 {
		return s[:2000] + "\n…"
	}
	return s
}
