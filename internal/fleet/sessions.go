// Package fleet unifies Axon's stateful multi-machine ControlPlane + WorkCard
// board with a Universal Code-Session Bridge capable of discovering, inspecting,
// and messaging open Axon terminals and active local git worktrees.
package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/control"
)

// CodeSession represents one live or recently active coding session / workspace
// discovered on this machine outside managed ControlPlane workers.
type CodeSession struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"` // "axon_tui", "git_worktree"
	Name       string    `json:"name"`
	Machine    string    `json:"machine,omitempty"` // when not the one that answers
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
	Project       string `json:"project"`
	Cwd           string `json:"cwd"`
	Branch        string `json:"branch,omitempty"`
	GitStatus     string `json:"git_status,omitempty"`
	DiffStat      string `json:"diff_stat,omitempty"`
	RecentCommits string `json:"recent_commits,omitempty"`
}

// SessionBridge discovers, inspects, and communicates with interactive Axon
// terminals and git repos.
type SessionBridge struct {
	VoiceDir string // e.g. ~/.config/axon/voice
	// Projects are the ones this machine offers, as its service lists them.
	Projects func() []control.Project
	// Alive, if set, tells a running terminal from one that ended without
	// saying so.
	Alive func(pid int) bool
}

// at is one of the user's other machines, asked about its own sessions.
type at struct {
	machine string
	do      func(ctx context.Context, action, target, prompt string) (result, receipt string, ok bool)
}

const (
	sessionWait  = 4 * time.Second
	mostSessions = 20
)

func (c *Coordinator) others(ctx context.Context) (all []at) {
	d, ok := c.Local.(*control.HTTPClient)
	if !ok || c.Elsewhere == nil {
		return nil
	}
	peers, _ := d.Peers(ctx)
	for _, p := range peers {
		if p.Local {
			continue
		}
		all = append(all, at{p.Name, func(ctx context.Context, action, target, prompt string) (string, string, bool) {
			ctx, cancel := context.WithTimeout(ctx, sessionWait)
			defer cancel()
			args, _ := json.Marshal(map[string]string{"action": action, "target": target, "prompt": prompt})
			result, receipt, there := c.Elsewhere(ctx, p.Name, "code_sessions", string(args))
			var failed struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal([]byte(result), &failed)
			return result, receipt, there && failed.Error == ""
		}})
	}
	return all
}

// tell gives the user's words to an open terminal. Where nobody sits, in a
// project or a terminal closed since, they are work like any other: checked,
// taken back and told the same way, and kept while that machine is off.
func (c *Coordinator) tell(ctx context.Context, target, prompt string) (string, string) {
	work := map[string]string{"action": "spawn", "prompt": prompt}
	dir, name, err := c.Sessions.resolveDir(target)
	machine, there := "", target
	// A drive letter is no machine.
	if m, rest, ok := strings.Cut(target, ":"); ok && err != nil && len(m) > 1 && m != "repo" {
		machine, there = c.called(ctx, m), rest
	}
	if parseTUIPID(there) == 0 {
		work["machine"], work["project"] = machine, strings.TrimPrefix(there, "repo:")
		if err == nil {
			work["project"], work["cwd"] = name, dir
		}
	} else {
		id := there
		if machine != "" {
			id = machine + ":" + there
		}
		was, known := c.terminals.Load(id)
		if !known || c.open(ctx, machine, there) {
			return c.message(ctx, machine, there, prompt)
		}
		s := was.(CodeSession)
		work["machine"], work["project"], work["cwd"] = machine, s.Name, s.Cwd
	}
	b, _ := json.Marshal(work)
	return c.execFleetAgents(ctx, string(b))
}

// open is whether a terminal is still there. Asked before anything is said to
// it: afterwards nobody could tell words that got lost from words that got in.
func (c *Coordinator) open(ctx context.Context, machine, id string) bool {
	list := []CodeSession{}
	if machine == "" {
		list = c.Sessions.List(ctx)
	}
	for _, o := range c.others(ctx) {
		if o.machine == machine {
			if result, _, ok := o.do(ctx, "list", "", ""); ok {
				_ = json.Unmarshal([]byte(result), &list)
			}
		}
	}
	return slices.ContainsFunc(list, func(s CodeSession) bool { return s.ID == id })
}

func (c *Coordinator) message(ctx context.Context, machine, id, prompt string) (string, string) {
	if machine == "" {
		out, err := c.Sessions.Message(ctx, id, prompt)
		if err != nil {
			return errJSON(err), "message session FAILED: " + err.Error()
		}
		return out, fmt.Sprintf("messaged session %q", id)
	}
	for _, o := range c.others(ctx) {
		if o.machine == machine {
			result, receipt, _ := o.do(ctx, "message", id, prompt)
			return result, receipt
		}
	}
	err := fmt.Errorf("%s is not on, so nobody got the message", machine)
	return errJSON(err), "message session FAILED: " + err.Error()
}

// sessions are those of all the user's machines, the latest first.
func (c *Coordinator) sessions(ctx context.Context) []CodeSession {
	out := c.Sessions.List(ctx)
	others := c.others(ctx)
	lists := make([][]CodeSession, len(others))
	var wg sync.WaitGroup
	for i, o := range others {
		wg.Go(func() {
			if result, _, ok := o.do(ctx, "list", "", ""); ok {
				_ = json.Unmarshal([]byte(result), &lists[i])
			}
			for j := range lists[i] {
				lists[i][j].Machine, lists[i][j].ID = o.machine, o.machine+":"+lists[i][j].ID
			}
		})
	}
	wg.Wait()
	for _, l := range lists {
		out = append(out, l...)
	}
	for _, s := range out {
		if s.PID > 0 {
			c.terminals.Store(s.ID, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out[:min(len(out), mostSessions)]
}

// NewSessionBridge constructs a bridge for this machine's live code sessions.
func NewSessionBridge(voiceDir string, projects func() []control.Project) *SessionBridge {
	return &SessionBridge{VoiceDir: voiceDir, Projects: projects}
}

// List discovers interactive Axon terminals and active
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

	// 1. Open terminals and editors: each keeps <pid>.json here while it runs.
	if sb.VoiceDir != "" {
		files, _ := filepath.Glob(filepath.Join(sb.VoiceDir, "*.json"))
		for _, f := range files {
			if _, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".json")); err != nil {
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

	// 2. Active git worktrees.
	for _, p := range sb.projects() {
		// Those touched in the last 72 hours, or enough to fill a short list.
		if p.Branch == "" || (time.Since(p.Updated) > 72*time.Hour && len(out) >= 10) {
			continue
		}
		add(CodeSession{
			ID:        "repo:" + p.Name,
			Kind:      "git_worktree",
			Name:      p.Name,
			Cwd:       p.Path,
			Branch:    p.Branch,
			Status:    "active",
			UpdatedAt: p.Updated,
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out[:min(len(out), mostSessions)]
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
		Branch:        runGit(cctx, dir, "branch", "--show-current"),
		GitStatus:     runGit(cctx, dir, "status", "--short"),
		DiffStat:      runGit(cctx, dir, "diff", "--stat"),
		RecentCommits: runGit(cctx, dir, "log", "-n", "4", "--oneline"),
	}
	return out, nil
}

// Message types prompt into an open Axon terminal ("tui-1234"). A project
// without one open is no one to talk to: it takes a worker.
func (sb *SessionBridge) Message(ctx context.Context, target, prompt string) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", errors.New("prompt is required")
	}
	pid := parseTUIPID(target)
	if pid <= 0 || sb.VoiceDir == "" {
		return "", fmt.Errorf("%q is not an open terminal, so nobody got the message", target)
	}
	if sb.Alive != nil && !sb.Alive(pid) {
		return "", errors.New("that terminal is closed, so nobody got the message")
	}
	var there struct {
		Cwd string `json:"cwd"`
	}
	if b, err := os.ReadFile(filepath.Join(sb.VoiceDir, strconv.Itoa(pid)+".json")); err == nil {
		_ = json.Unmarshal(b, &there)
	}
	payload, _ := json.Marshal(map[string]string{"text": prompt, "cwd": there.Cwd})
	if err := os.MkdirAll(sb.VoiceDir, 0o700); err != nil {
		return "", err
	}
	octx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := atomicfile.Offer(octx, filepath.Join(sb.VoiceDir, strconv.Itoa(pid)+".in.json"), payload, 0o600); err != nil {
		return "", err
	}
	return fmt.Sprintf(`{"delivered":"axon_tui_inbox","pid":%d}`, pid), nil
}

func (sb *SessionBridge) projects() []control.Project {
	if sb.Projects == nil {
		return nil
	}
	return sb.Projects()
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
	for _, p := range sb.projects() {
		if control.SameName(p.Name, q) {
			return p.Path, p.Name, nil
		}
	}
	return "", "", fmt.Errorf("project or directory %q not found", query)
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
