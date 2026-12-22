package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/atakang7/axon/v2/internal/control"
)

// ClaudeDriver drives the Claude Code CLI (`claude -p --output-format stream-json`)
// with automatic multi-turn `--resume <session_id>`, live tool progress events,
// and clean process-tree interrupts on Windows, macOS, and Linux.
type ClaudeDriver struct {
	Bin        string // optional explicit binary path (defaults to exec.LookPath("claude"))
	BaseFolder string
	ExtraArgs  []string
}

func NewClaudeDriver(baseFolder string) *ClaudeDriver {
	var extra []string
	if raw := strings.TrimSpace(os.Getenv("AXON_CLAUDE_ARGS")); raw != "" {
		extra = strings.Fields(raw)
	}
	return &ClaudeDriver{BaseFolder: baseFolder, ExtraArgs: extra}
}

func (d *ClaudeDriver) Kind() string { return "claude" }

func (d *ClaudeDriver) resolveBin() (string, error) {
	if d.Bin != "" {
		return d.Bin, nil
	}
	return exec.LookPath("claude")
}

func (d *ClaudeDriver) Info() RunnerInfo {
	bin, err := d.resolveBin()
	if err != nil {
		return RunnerInfo{Kind: "claude", Label: "Claude Code", Available: false, Detail: "claude CLI not in PATH"}
	}
	return RunnerInfo{Kind: "claude", Label: "Claude Code", Available: true, Detail: bin}
}

func (d *ClaudeDriver) Open(_ context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
	bin, err := d.resolveBin()
	if err != nil {
		return nil, fmt.Errorf("claude runner unavailable: %w", err)
	}
	cwd := WorkDir(d.BaseFolder, spec)
	resumeID := ""
	// Only pass --resume if sessionID already looks like a persisted Claude UUID,
	// not an auto-generated "worker-..." placeholder.
	if !strings.HasPrefix(sessionID, "worker-") && strings.TrimSpace(sessionID) != "" {
		resumeID = strings.TrimSpace(sessionID)
	}
	return &claudeHandle{
		bin:       bin,
		cwd:       cwd,
		model:     spec.Model,
		extraArgs: append([]string(nil), d.ExtraArgs...),
		resumeID:  resumeID,
	}, nil
}

type claudeHandle struct {
	bin       string
	cwd       string
	model     string
	extraArgs []string

	mu       sync.Mutex
	resumeID string
	active   *exec.Cmd
	pid      int
	cancel   context.CancelFunc
}

// RunnerSessionID is the id a later process resumes this conversation with.
func (h *claudeHandle) RunnerSessionID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.resumeID
}

func (h *claudeHandle) PID() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pid
}

func (h *claudeHandle) Step(ctx context.Context, prompt string, onTool func(string)) (string, error) {
	sctx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	h.cancel = cancel
	resume := h.resumeID
	model := h.model
	h.mu.Unlock()
	defer func() {
		cancel()
		h.mu.Lock()
		h.cancel = nil
		h.active = nil
		h.mu.Unlock()
	}()

	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions"}
	if resume != "" {
		args = append(args, "--resume", resume)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	args = append(args, h.extraArgs...)
	args = append(args, prompt)

	cmd := exec.CommandContext(sctx, h.bin, args...)
	cmd.Dir = h.cwd
	configureCmdGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return "", err
	}
	h.mu.Lock()
	h.active = cmd
	if cmd.Process != nil {
		h.pid = cmd.Process.Pid
	}
	h.mu.Unlock()

	var finalResult, failure string
	var textAccum strings.Builder

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "{") {
			textAccum.WriteString(line + "\n")
			continue
		}
		var ev struct {
			Type      string `json:"type"`
			SessionID string `json:"session_id"`
			Result    string `json:"result"`
			IsError   bool   `json:"is_error"`
			Subtype   string `json:"subtype"`
			Message   struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
					Name string `json:"name"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.SessionID != "" {
			h.mu.Lock()
			h.resumeID = ev.SessionID
			h.mu.Unlock()
		}
		switch ev.Type {
		case "assistant":
			for _, part := range ev.Message.Content {
				switch part.Type {
				case "tool_use":
					if onTool != nil && part.Name != "" {
						onTool(part.Name)
					}
				case "text":
					if strings.TrimSpace(part.Text) != "" {
						textAccum.WriteString(part.Text + "\n")
					}
				}
			}
		case "user":
			if onTool != nil {
				onTool("")
			}
		case "result":
			if onTool != nil {
				onTool("")
			}
			if ev.Result != "" {
				finalResult = ev.Result
			}
			// A login, quota or API failure arrives as a normal-looking result.
			if failure = ""; ev.IsError {
				if failure = strings.TrimSpace(ev.Result); failure == "" {
					failure = "turn failed: " + ev.Subtype
				}
			}
		}
	}

	waitErr := cmd.Wait()
	if sctx.Err() != nil {
		return "", context.Canceled
	}
	out := strings.TrimSpace(finalResult)
	if out == "" {
		out = strings.TrimSpace(textAccum.String())
	}
	if failure != "" {
		return "", errors.New("claude: " + failure)
	}
	if waitErr != nil && finalResult == "" { // died before finishing the turn
		return "", errors.New("claude: " + exitReason(stderr.String(), out, waitErr))
	}
	return out, nil
}

func (h *claudeHandle) Interrupt() bool {
	h.mu.Lock()
	c := h.cancel
	cmd := h.active
	h.mu.Unlock()
	if cmd != nil {
		killCmdTree(cmd)
	}
	if c != nil {
		c()
		return true
	}
	return false
}

func (h *claudeHandle) Configure(patch control.ConfigPatch) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if patch.Model != nil {
		h.model = control.NormalizeModel(*patch.Model)
	}
	return nil
}

func (h *claudeHandle) Close() error {
	h.Interrupt()
	return nil
}

// exitReason says why a CLI exited with an error: what it wrote to stderr, else
// the last thing it said, else the exit status.
func exitReason(stderr, out string, err error) string {
	for _, s := range []string{stderr, out} {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return err.Error()
}

// WorkDir is the folder a worker starts in: the one asked for, else the
// project's under baseFolder, else baseFolder. It is always absolute, because a
// worker that is resumed later may start from somewhere else.
func WorkDir(baseFolder string, spec control.SpawnSpec) string {
	base := baseFolder
	if abs, err := filepath.Abs(base); err == nil { // the working directory if empty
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
