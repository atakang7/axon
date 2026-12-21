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
	"strings"
	"sync"

	"github.com/atakang7/axon/v2/internal/control"
)

// CodexDriver drives the OpenAI Codex CLI (`codex exec --json --full-auto` and
// `codex exec resume <thread_id>`) across Windows, macOS, and Linux.
type CodexDriver struct {
	Bin        string
	BaseFolder string
	ExtraArgs  []string
}

func NewCodexDriver(baseFolder string) *CodexDriver {
	var extra []string
	if raw := strings.TrimSpace(os.Getenv("AXON_CODEX_ARGS")); raw != "" {
		extra = strings.Fields(raw)
	}
	return &CodexDriver{BaseFolder: baseFolder, ExtraArgs: extra}
}

func (d *CodexDriver) Kind() string { return "codex" }

func (d *CodexDriver) resolveBin() (string, error) {
	if d.Bin != "" {
		return d.Bin, nil
	}
	return exec.LookPath("codex")
}

func (d *CodexDriver) Info() RunnerInfo {
	bin, err := d.resolveBin()
	if err != nil {
		return RunnerInfo{Kind: "codex", Label: "Codex", Available: false, Detail: "codex CLI not in PATH"}
	}
	return RunnerInfo{Kind: "codex", Label: "Codex", Available: true, Detail: bin}
}

func (d *CodexDriver) Open(_ context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
	bin, err := d.resolveBin()
	if err != nil {
		return nil, fmt.Errorf("codex runner unavailable: %w", err)
	}
	threadID := ""
	if !strings.HasPrefix(sessionID, "worker-") && strings.TrimSpace(sessionID) != "" {
		threadID = strings.TrimSpace(sessionID)
	}
	return &codexHandle{
		bin:       bin,
		cwd:       resolveCwd(d.BaseFolder, spec),
		model:     spec.Model,
		extraArgs: append([]string(nil), d.ExtraArgs...),
		threadID:  threadID,
	}, nil
}

type codexHandle struct {
	bin       string
	cwd       string
	model     string
	extraArgs []string

	mu       sync.Mutex
	threadID string
	active   *exec.Cmd
	pid      int
	cancel   context.CancelFunc
}

// RunnerSessionID is the id a later process resumes this conversation with.
func (h *codexHandle) RunnerSessionID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.threadID
}

func (h *codexHandle) PID() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pid
}

func (h *codexHandle) Step(ctx context.Context, prompt string, onTool func(string)) (string, error) {
	sctx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	h.cancel = cancel
	threadID := h.threadID
	model := h.model
	h.mu.Unlock()
	defer func() {
		cancel()
		h.mu.Lock()
		h.cancel = nil
		h.active = nil
		h.mu.Unlock()
	}()

	var args []string
	if threadID != "" {
		args = []string{"exec", "resume", threadID, "--json", "--full-auto"}
	} else {
		args = []string{"exec", "--json", "--full-auto", "--skip-git-repo-check"}
	}
	if model != "" {
		args = append(args, "-m", model)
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

	var messages []string
	failure, completed := "", false
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "{") {
			messages = append(messages, line)
			continue
		}
		var ev struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
			Error    struct {
				Message string `json:"message"`
			} `json:"error"`
			Item struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Command string `json:"command"`
			} `json:"item"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.ThreadID != "" {
			h.mu.Lock()
			h.threadID = ev.ThreadID
			h.mu.Unlock()
		}
		switch ev.Type {
		case "turn.failed":
			if failure = strings.TrimSpace(ev.Error.Message); failure == "" {
				failure = "turn failed"
			}
		case "turn.completed":
			failure, completed = "", true
		case "item.started":
			if onTool != nil && ev.Item.Type != "" && ev.Item.Type != "agent_message" {
				onTool(ev.Item.Type)
			}
		case "item.completed":
			if onTool != nil {
				onTool("")
			}
			if ev.Item.Type == "agent_message" && strings.TrimSpace(ev.Item.Text) != "" {
				messages = append(messages, strings.TrimSpace(ev.Item.Text))
			}
		}
	}

	waitErr := cmd.Wait()
	if sctx.Err() != nil {
		return "", context.Canceled
	}
	out := strings.TrimSpace(strings.Join(messages, "\n\n"))
	if failure != "" {
		return "", errors.New("codex: " + failure)
	}
	if waitErr != nil && !completed { // died before finishing the turn
		return "", errors.New("codex: " + exitReason(stderr.String(), out, waitErr))
	}
	return out, nil
}

func (h *codexHandle) Interrupt() bool {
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

func (h *codexHandle) Configure(patch control.ConfigPatch) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if patch.Model != nil {
		h.model = control.NormalizeModel(*patch.Model)
	}
	return nil
}

func (h *codexHandle) Close() error {
	h.Interrupt()
	return nil
}
