package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/policy"
)

// ACPDriver drives any coding agent that speaks ACP over stdio (such as Claude
// Code via claude-code-acp or Codex via codex-acp) through one shared client.
type ACPDriver struct {
	RunnerKind  string
	RunnerLabel string
	DefaultBin  string
	DefaultPkg  string // the npm package npx can fetch when DefaultBin is absent
	Bin         string
	BaseFolder  string
	ExtraArgs   []string
	May         May

	own bool // the agent is Axon's: it takes a spec whole and keeps its session by the worker's id
}

// May is how a runner asks this machine, whose rules or person then answer.
type May struct {
	// Fetch asks whether the runner called who may download pkg and run it.
	// Without one nothing is ever downloaded.
	Fetch func(ctx context.Context, who, pkg string) error
	// Use asks whether who may make this call in this job. Without one the answer is no.
	Use func(ctx context.Context, who, job string, call policy.Call) error
}

// NewClaudeDriver drives Claude Code through its ACP adapter (claude-code-acp),
// or, once the person says yes, through the one npx downloads.
func NewClaudeDriver(baseFolder string, may May) *ACPDriver {
	var extra []string
	if raw := strings.TrimSpace(os.Getenv("AXON_CLAUDE_ARGS")); raw != "" {
		extra = strings.Fields(raw)
	}
	return &ACPDriver{
		RunnerKind:  "claude",
		RunnerLabel: "Claude Code",
		DefaultBin:  "claude-code-acp",
		DefaultPkg:  "@zed-industries/claude-code-acp",
		Bin:         strings.TrimSpace(os.Getenv("AXON_CLAUDE_ACP_BIN")),
		BaseFolder:  baseFolder,
		ExtraArgs:   extra,
		May:         may,
	}
}

// NewCodexDriver drives OpenAI Codex through its ACP adapter (codex-acp),
// or, once the person says yes, through the one npx downloads.
func NewCodexDriver(baseFolder string, may May) *ACPDriver {
	var extra []string
	if raw := strings.TrimSpace(os.Getenv("AXON_CODEX_ARGS")); raw != "" {
		extra = strings.Fields(raw)
	}
	return &ACPDriver{
		RunnerKind:  "codex",
		RunnerLabel: "Codex",
		DefaultBin:  "codex-acp",
		DefaultPkg:  "@zed-industries/codex-acp",
		Bin:         strings.TrimSpace(os.Getenv("AXON_CODEX_ACP_BIN")),
		BaseFolder:  baseFolder,
		ExtraArgs:   extra,
		May:         may,
	}
}

func (d *ACPDriver) Kind() string { return d.RunnerKind }

// resolveCommand finds the adapter. fetch names the package that has to be
// downloaded first, and is empty when the adapter is already here.
func (d *ACPDriver) resolveCommand() (bin string, args []string, fetch string, err error) {
	if d.Bin != "" {
		return d.Bin, append([]string(nil), d.ExtraArgs...), "", nil
	}
	if bin, err := exec.LookPath(d.DefaultBin); err == nil {
		return bin, append([]string(nil), d.ExtraArgs...), "", nil
	}
	if d.DefaultPkg != "" && d.May.Fetch != nil {
		if npx, err := exec.LookPath("npx"); err == nil {
			args := append([]string{"-y", d.DefaultPkg}, d.ExtraArgs...)
			return npx, args, d.DefaultPkg, nil
		}
	}
	return "", nil, "", fmt.Errorf("%s is not installed: run `npm install -g %s`", d.DefaultBin, d.DefaultPkg)
}

func (d *ACPDriver) Info() RunnerInfo {
	bin, args, fetch, err := d.resolveCommand()
	if err != nil {
		return RunnerInfo{
			Kind:      d.RunnerKind,
			Label:     d.RunnerLabel,
			Available: false,
			Detail:    err.Error(),
		}
	}
	detail := bin
	if len(args) > 0 {
		detail += " " + strings.Join(args, " ")
	}
	if fetch != "" {
		detail = "asks you before it downloads " + fetch
	}
	return RunnerInfo{
		Kind:      d.RunnerKind,
		Label:     d.RunnerLabel,
		Available: true,
		Detail:    detail,
	}
}

func (d *ACPDriver) Open(ctx context.Context, spec home.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
	bin, args, fetch, err := d.resolveCommand()
	if err == nil && fetch != "" {
		err = d.May.Fetch(ctx, d.RunnerLabel, fetch)
	}
	if err != nil {
		return nil, fmt.Errorf("%s runner unavailable: %w", d.RunnerKind, err)
	}
	cwd := WorkDir(d.BaseFolder, spec)
	h := &acpHandle{kind: d.RunnerKind, own: d.own}
	var env []string
	if d.own {
		own, ownEnv := axonArgs(spec, sessionID)
		args, env = append(args, own...), ownEnv
	}
	agent, pid, err := acp.Start(ctx, cwd, bin, args, env, acp.Window{
		Info:   acp.Info{Name: "axon-daemon"},
		Update: h.onUpdate,
		Ask:    func(ctx context.Context, q acp.Question) string { return d.ask(ctx, sessionID, cwd, q) },
	})
	if err != nil {
		return nil, fmt.Errorf("%s: start: %w", d.RunnerKind, err)
	}
	resumeID := sessionID
	var meta json.RawMessage
	if d.own {
		// It was given one session to keep; that is the one to open.
		resumeID, meta = "", json.RawMessage(`{"axon":{"path":""}}`)
	} else if strings.HasPrefix(resumeID, "worker-") {
		resumeID = ""
	}
	opened, err := agent.Open(ctx, acp.Open{SessionID: resumeID, Cwd: cwd, Meta: meta, MCPServers: d.tools(cwd)})
	if err != nil {
		agent.Hangup()
		return nil, fmt.Errorf("%s: open session: %w", d.RunnerKind, err)
	}
	if err := askFirst(ctx, agent, opened); err != nil && !d.own {
		agent.Hangup()
		return nil, fmt.Errorf("%s: %w", d.RunnerKind, err)
	}
	h.agent = agent
	h.pid = pid
	h.sessionID = opened.SessionID
	if spec.Model != "" && !d.own {
		_ = agent.Set(ctx, h.sessionID, "model", spec.Model)
	}
	return h, nil
}

// tools are what an agent of another make gets from Axon: the ones for your
// other machines. An axon agent starts them itself, when its axon.yaml says so.
func (d *ACPDriver) tools(cwd string) []acp.MCPServer {
	exe, first, err := piece.Program(piece.Daemon)
	if d.own || err != nil {
		return nil
	}
	return []acp.MCPServer{{Name: "axon-devices", Command: exe, Args: append(first, "tools", "-agent", d.RunnerKind, "-dir", cwd), Env: []acp.EnvVar{}}}
}

// askFirst takes an agent that would work without asking, as its own settings
// can have it, back to a mode in which it asks.
func askFirst(ctx context.Context, agent *acp.Agent, opened acp.Opened) error {
	m := opened.Modes
	if m == nil || slices.Contains([]string{"", "default", "auto", "read-only", "plan"}, m.Current) {
		return nil
	}
	for _, want := range []string{"default", "auto"} {
		if slices.ContainsFunc(m.Available, func(one acp.Mode) bool { return one.ID == want }) {
			return agent.SetMode(ctx, opened.SessionID, want)
		}
	}
	return fmt.Errorf("it works in the mode %q, which does not ask, and has none that does", m.Current)
}

// ask passes an agent's "may I?" on to this machine, and brings back the answer
// in the agent's own options. The runner never says yes by itself. The yes is
// always for once: what holds longer is the machine's rules' to remember.
func (d *ACPDriver) ask(ctx context.Context, job, cwd string, q acp.Question) string {
	call := policy.Call{Kind: cmp.Or(q.ToolCall.ToolKind, "other"), Title: q.ToolCall.Title, Input: q.ToolCall.RawInput, Cwd: cwd}
	for _, at := range q.ToolCall.Locations {
		call.Paths = append(call.Paths, at.Path)
	}
	kinds := []string{"reject_once", "reject_always"}
	if d.May.Use != nil && d.May.Use(ctx, d.RunnerLabel, job, call) == nil {
		kinds = []string{"allow_once", "allow_always"}
	}
	for _, kind := range kinds {
		for _, opt := range q.Options {
			if opt.Kind == kind {
				return opt.ID
			}
		}
	}
	return ""
}

type acpHandle struct {
	kind      string
	own       bool
	agent     *acp.Agent
	pid       int
	sessionID string

	mu     sync.Mutex
	reply  strings.Builder
	onTool func(string)
	closed bool
}

func (h *acpHandle) PID() int { return h.pid }

// RunnerSessionID is empty for Axon's own agents: they resume by the worker's id.
func (h *acpHandle) RunnerSessionID() string {
	if h.own {
		return ""
	}
	return h.sessionID
}

// Gone says the agent's program has ended.
func (h *acpHandle) Gone() bool {
	select {
	case <-h.agent.Gone():
		return true
	default:
		return false
	}
}

func (h *acpHandle) onUpdate(_ string, u acp.Update) {
	h.mu.Lock()
	onTool := h.onTool
	switch u.Kind {
	case acp.UpdateAgent:
		h.reply.WriteString(u.Text())
	case acp.UpdateTool:
		h.mu.Unlock()
		if onTool != nil && u.Title != "" {
			onTool(u.Title)
		}
		return
	case acp.UpdateToolNews:
		h.mu.Unlock()
		if onTool != nil {
			onTool("")
		}
		return
	}
	h.mu.Unlock()
}

func (h *acpHandle) Step(ctx context.Context, prompt string, onTool func(string)) (string, error) {
	h.mu.Lock()
	h.reply.Reset()
	h.onTool = onTool
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.onTool = nil
		h.mu.Unlock()
	}()

	done, err := h.agent.Prompt(ctx, acp.Prompt{
		SessionID: h.sessionID,
		Prompt:    []acp.Block{acp.Text(prompt)},
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return "", context.Canceled
		}
		return "", fmt.Errorf("%s: %w", h.kind, err)
	}
	if done.StopReason == acp.StopCancelled {
		return "", context.Canceled
	}
	h.mu.Lock()
	out := strings.TrimSpace(h.reply.String())
	h.mu.Unlock()
	return out, nil
}

func (h *acpHandle) Interrupt() bool {
	if h.agent == nil {
		return false
	}
	return h.agent.Cancel(h.sessionID) == nil
}

func (h *acpHandle) Configure(patch home.ConfigPatch) error {
	if h.agent == nil {
		return nil
	}
	if h.own && patch.ContextLimit != nil {
		err := h.agent.Call(context.Background(), "_axon/set_context_limit", map[string]any{"sessionId": h.sessionID, "tokens": *patch.ContextLimit}, nil)
		if err != nil {
			return err
		}
	}
	if patch.Model == nil {
		return nil
	}
	return h.agent.Set(context.Background(), h.sessionID, "model", home.NormalizeModel(*patch.Model))
}

func (h *acpHandle) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	h.mu.Unlock()
	if h.agent != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = h.agent.CloseSession(ctx, h.sessionID)
		cancel()
		h.agent.Hangup()
	}
	return nil
}

// WorkDir is the folder a worker starts in: the one asked for, else the
// project's under baseFolder, else baseFolder. It is always absolute, because a
// worker that is resumed later may start from somewhere else.
func WorkDir(baseFolder string, spec home.SpawnSpec) string {
	base := baseFolder
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	for _, d := range []string{strings.TrimSpace(spec.Cwd), strings.TrimSpace(spec.Project)} {
		if d == "" {
			continue
		}
		for _, dir := range []string{filepath.Join(base, d), filepath.Join(base, "projects", d)} {
			if filepath.IsAbs(d) {
				dir = d
			}
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				return dir
			}
		}
	}
	return base
}
