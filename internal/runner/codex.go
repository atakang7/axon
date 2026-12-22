package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/atakang7/axon/v2/internal/control"
)

// CodexDriver drives the OpenAI Codex CLI (`codex exec --json` and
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
		return RunnerInfo{Kind: "codex", Label: "Codex", Also: []string{"OpenAI Codex"}, Available: false, Detail: "codex CLI not in PATH"}
	}
	return RunnerInfo{Kind: "codex", Label: "Codex", Also: []string{"OpenAI Codex"}, Available: true, Detail: bin}
}

func (d *CodexDriver) Open(_ context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
	bin, err := d.resolveBin()
	if err != nil {
		return nil, fmt.Errorf("codex runner unavailable: %w", err)
	}
	dir, err := WorkDir(d.BaseFolder, spec)
	if err != nil {
		return nil, err
	}
	return &codexHandle{cli: newCLI(bin, dir, d.ExtraArgs, spec.Model, sessionID)}, nil
}

type codexHandle struct {
	*cli
	look bool
}

// Look has Codex's own sandbox keep it from writing, and takes away the servers
// the user gave it: their tools run outside of that sandbox.
func (h *codexHandle) Look(only bool) { h.look = only }

// limits are the settings that hold for this turn.
func (h *codexHandle) limits(ctx context.Context) ([]string, error) {
	if !h.look {
		return []string{"-c", `sandbox_mode="workspace-write"`}, nil
	}
	var out strings.Builder
	var servers []struct {
		Name string `json:"name"`
	}
	_, err := h.run(ctx, func(string, string) []string {
		return append([]string{"mcp", "list", "--json"}, h.extraArgs...)
	}, func(line string) { out.WriteString(line) })
	if err == nil {
		err = json.Unmarshal([]byte(out.String()), &servers)
	}
	if errors.Is(err, context.Canceled) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("codex: can't tell which servers to leave out of a question: %w", err)
	}
	set := []string{"-c", `sandbox_mode="read-only"`}
	for _, s := range servers {
		set = append(set, "-c", "mcp_servers."+s.Name+".enabled=false")
	}
	return set, nil
}

func (h *codexHandle) Step(ctx context.Context, prompt string, onTool func(string)) (string, error) {
	var messages []string
	failure, completed := "", false
	limits, err := h.limits(ctx)
	if err != nil {
		return "", err
	}

	args := func(session, model string) []string {
		args := []string{"exec"}
		if session != "" {
			args = append(args, "resume", session)
		}
		// Resume knows no --sandbox, but both take the setting.
		args = append(args, "--json", "--skip-git-repo-check")
		if model != "" {
			args = append(args, "-m", model)
		}
		return append(append(append(args, h.extraArgs...), limits...), prompt)
	}
	stderr, waitErr := h.run(ctx, args, func(line string) {
		if !strings.HasPrefix(line, "{") {
			messages = append(messages, line)
			return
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
			return
		}
		h.setSession(ev.ThreadID)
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
	})
	if errors.Is(waitErr, context.Canceled) {
		return "", waitErr
	}
	out := strings.TrimSpace(strings.Join(messages, "\n\n"))
	if failure != "" {
		return "", stopped("Codex", "codex login", failure)
	}
	if waitErr != nil && !completed { // died before finishing the turn
		return "", stopped("Codex", "codex login", exitReason(stderr, out, waitErr))
	}
	return out, nil
}
