package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/control"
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
	MayFetch    MayFetch
}

// MayFetch asks a person whether the runner called who may download pkg and run
// it. Without one nothing is ever downloaded.
type MayFetch func(ctx context.Context, who, pkg string) error

// NewClaudeDriver drives Claude Code through its ACP adapter (claude-code-acp),
// or, once mayFetch says yes, through the one npx downloads.
func NewClaudeDriver(baseFolder string, mayFetch MayFetch) *ACPDriver {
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
		MayFetch:    mayFetch,
	}
}

// NewCodexDriver drives OpenAI Codex through its ACP adapter (codex-acp),
// or, once mayFetch says yes, through the one npx downloads.
func NewCodexDriver(baseFolder string, mayFetch MayFetch) *ACPDriver {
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
		MayFetch:    mayFetch,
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
	if d.DefaultPkg != "" && d.MayFetch != nil {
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

func (d *ACPDriver) Open(ctx context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
	bin, args, fetch, err := d.resolveCommand()
	if err == nil && fetch != "" {
		err = d.MayFetch(ctx, d.RunnerLabel, fetch)
	}
	if err != nil {
		return nil, fmt.Errorf("%s runner unavailable: %w", d.RunnerKind, err)
	}
	cwd := WorkDir(d.BaseFolder, spec)
	h := &acpHandle{kind: d.RunnerKind}
	agent, pid, err := acp.Start(ctx, cwd, bin, args, nil, acp.Window{
		Info:   acp.Info{Name: "axon-daemon"},
		Update: h.onUpdate,
		Ask:    autoApprove,
	})
	if err != nil {
		return nil, fmt.Errorf("%s: start ACP adapter: %w", d.RunnerKind, err)
	}
	resumeID := sessionID
	if strings.HasPrefix(resumeID, "worker-") {
		resumeID = ""
	}
	opened, err := agent.Open(ctx, acp.Open{SessionID: resumeID, Cwd: cwd})
	if err != nil {
		agent.Hangup()
		return nil, fmt.Errorf("%s: open session: %w", d.RunnerKind, err)
	}
	h.agent = agent
	h.pid = pid
	h.sessionID = opened.SessionID
	if spec.Model != "" {
		_ = agent.Set(ctx, h.sessionID, "model", spec.Model)
	}
	return h, nil
}

func autoApprove(_ context.Context, q acp.Question) string {
	for _, opt := range q.Options {
		if opt.Kind == "allow_once" || opt.Kind == "allow_always" {
			return opt.ID
		}
	}
	if len(q.Options) > 0 {
		return q.Options[0].ID
	}
	return ""
}

type acpHandle struct {
	kind      string
	agent     *acp.Agent
	pid       int
	sessionID string

	mu     sync.Mutex
	reply  strings.Builder
	onTool func(string)
	closed bool
}

func (h *acpHandle) PID() int                { return h.pid }
func (h *acpHandle) RunnerSessionID() string { return h.sessionID }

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

func (h *acpHandle) Configure(patch control.ConfigPatch) error {
	if h.agent == nil || patch.Model == nil {
		return nil
	}
	return h.agent.Set(context.Background(), h.sessionID, "model", control.NormalizeModel(*patch.Model))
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
		_ = h.agent.CloseSession(context.Background(), h.sessionID)
		h.agent.Hangup()
	}
	return nil
}

// WorkDir is the folder a worker starts in: the one asked for, else the
// project's under baseFolder, else baseFolder. It is always absolute, because a
// worker that is resumed later may start from somewhere else.
func WorkDir(baseFolder string, spec control.SpawnSpec) string {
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
