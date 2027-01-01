// Package tools is what Axon Voice uses to talk to your agents: start one, tell
// one something, hear what it did, on any of your machines.
package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/acp"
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
	l := sessionList{seen: map[string]bool{}}
	sb.addLiveAgents(ctx, &l)
	sb.addPresenceFiles(&l)
	addClaudeSessions(&l)
	sb.addWorktrees(&l)

	sort.Slice(l.items, func(i, j int) bool { return l.items[i].UpdatedAt.After(l.items[j].UpdatedAt) })
	if len(l.items) > 20 {
		l.items = l.items[:20]
	}
	return l.items
}

// sessionList collects sessions and keeps the first of any duplicates.
type sessionList struct {
	seen  map[string]bool
	items []CodeSession
}

func (l *sessionList) add(cs CodeSession) {
	key := cs.Kind + ":" + cs.ID + ":" + cs.Cwd
	if l.seen[key] {
		return
	}
	l.seen[key] = true
	l.items = append(l.items, cs)
}

// addLiveAgents adds the interactive Axon TUI agents registered on GET /agents.
func (sb *SessionBridge) addLiveAgents(ctx context.Context, l *sessionList) {
	if sb.DaemonURL == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sb.DaemonURL+"/agents", nil)
	if err != nil {
		return
	}
	resp, err := sb.client().Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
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
	for _, c := range cards {
		if strings.Contains(c.ID, ":w") {
			continue // already shown in fleet_agents
		}
		if c.ID == "" && c.PID > 0 {
			c.ID = fmt.Sprintf("tui-%d", c.PID)
		}
		if c.Name == "" && c.Cwd != "" {
			c.Name = filepath.Base(c.Cwd)
		}
		l.add(CodeSession{
			ID:        c.ID,
			Kind:      "axon_tui",
			Name:      c.Name,
			PID:       c.PID,
			Cwd:       c.Cwd,
			Status:    cmp.Or(c.State, "active"),
			Topic:     cmp.Or(c.Topic, c.LastUserInput),
			UpdatedAt: c.UpdatedAt,
		})
	}
}

// voiceStateFiles sit beside the <pid>.json presence files and are not sessions.
var voiceStateFiles = map[string]bool{
	"memory.json": true, "profile.json": true, "prefs.json": true, "providers.json": true, "conversation.json": true,
}

// addPresenceFiles adds standalone Axon windows from their ACP sockets and
// any legacy <pid>.json presence files.
func (sb *SessionBridge) addPresenceFiles(l *sessionList) {
	for _, pid := range acp.ListDoors() {
		if !proctree.PIDAlive(pid) {
			continue
		}
		l.add(CodeSession{
			ID:        fmt.Sprintf("tui-%d", pid),
			Kind:      "axon_tui",
			Name:      fmt.Sprintf("axon-%d", pid),
			PID:       pid,
			Status:    "active",
			UpdatedAt: time.Now(),
		})
	}
	if sb.VoiceDir == "" {
		return
	}
	files, _ := filepath.Glob(filepath.Join(sb.VoiceDir, "*.json"))
	for _, f := range files {
		if base := filepath.Base(f); strings.HasSuffix(base, ".in.json") || voiceStateFiles[base] {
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
		if json.Unmarshal(b, &p) != nil || p.PID <= 0 {
			continue
		}
		status := "idle"
		if p.Busy {
			status = "working"
		}
		updated := time.Now()
		if fi, err := os.Stat(f); err == nil {
			updated = fi.ModTime()
		}
		l.add(CodeSession{
			ID:        fmt.Sprintf("tui-%d", p.PID),
			Kind:      "axon_tui",
			Name:      filepath.Base(p.Cwd),
			PID:       p.PID,
			Cwd:       p.Cwd,
			Status:    status,
			Topic:     p.Topic,
			UpdatedAt: updated,
		})
	}
}

// addClaudeSessions adds the Claude Code projects used in the last 48 hours.
func addClaudeSessions(l *sessionList) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	dir := filepath.Join(home, ".claude", "projects")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) >= 48*time.Hour {
			continue
		}
		l.add(CodeSession{
			ID:        "claude:" + e.Name(),
			Kind:      "claude_code",
			Name:      e.Name(),
			Cwd:       filepath.Join(dir, e.Name()),
			Status:    "recent",
			UpdatedAt: info.ModTime(),
		})
	}
}

// addWorktrees adds the git repos under the project roots. Repos untouched for
// 72 hours only fill the list up to 10.
func (sb *SessionBridge) addWorktrees(l *sessionList) {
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
			head, err := os.Stat(headPath)
			if err != nil {
				continue
			}
			updated := head.ModTime()
			if index, err := os.Stat(filepath.Join(dir, ".git", "index")); err == nil && index.ModTime().After(updated) {
				updated = index.ModTime()
			}
			if time.Since(updated) > 72*time.Hour && len(l.items) >= 10 {
				continue
			}
			l.add(CodeSession{
				ID:        "repo:" + e.Name(),
				Kind:      "git_worktree",
				Name:      e.Name(),
				Cwd:       dir,
				Branch:    readBranch(headPath),
				Status:    "active",
				UpdatedAt: updated,
			})
		}
	}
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

	// 1. Direct interactive Axon window delivery over its local ACP socket.
	if pid := parseTUIPID(target); pid > 0 {
		reply, err := messageACP(ctx, pid, prompt)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"delivered": "axon_acp", "pid": pid, "reply": reply})
		return string(b), nil
	}

	dir, name, err := sb.resolveDir(target)
	if err != nil {
		return "", err
	}

	// 2. External CLI turn when driver == "claude" or "codex" and binary exists.
	oneShot := map[string][]string{"claude": {"-p", prompt}, "codex": {"exec", prompt}}
	cli := strings.ToLower(strings.TrimSpace(driver))
	if args := oneShot[cli]; args != nil {
		if bin, err := exec.LookPath(cli); err == nil {
			reply, err := askCLI(ctx, bin, dir, args)
			if err != nil {
				return "", fmt.Errorf("%s CLI failed: %w", cli, err)
			}
			b, _ := json.Marshal(map[string]string{"delivered": cli + "_cli", "project": name, "reply": reply})
			return string(b), nil
		}
	}

	// 3. Universal workspace handoff note (.axon-handoff.md) readable by any IDE/agent session.
	handoffPath := filepath.Join(dir, ".axon-handoff.md")
	note := fmt.Sprintf("# Axon Voice Handoff (%s)\n\n%s\n", time.Now().Format(time.RFC3339), prompt)
	if err := os.WriteFile(handoffPath, []byte(note), 0o644); err != nil {
		return "", err
	}
	b, _ := json.Marshal(map[string]string{"delivered": "workspace_handoff", "project": name, "path": handoffPath})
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

func messageACP(ctx context.Context, pid int, prompt string) (string, error) {
	door, err := acp.DoorPath(pid)
	if err != nil {
		return "", err
	}
	c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", door)
	if err != nil {
		return "", fmt.Errorf("connect to axon %d: %w", pid, err)
	}
	var reply strings.Builder
	agent, err := acp.Dial(ctx, c, acp.Window{
		Info: acp.Info{Name: "axon-voice"},
		Update: func(_ string, u acp.Update) {
			if u.Kind == acp.UpdateAgent {
				reply.WriteString(u.Text())
			}
		},
	})
	if err != nil {
		_ = c.Close()
		return "", err
	}
	defer agent.Hangup()
	if err := agent.Call(ctx, acp.MethodPrompt, acp.Prompt{Prompt: []acp.Block{acp.Text(prompt)}}, nil); err != nil {
		return "", err
	}
	return strings.TrimSpace(reply.String()), nil
}
