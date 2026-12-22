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
	"strings"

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
	dir, err := WorkDir(d.BaseFolder, spec)
	if err != nil {
		return nil, err
	}
	return &claudeHandle{cli: newCLI(bin, dir, d.ExtraArgs, spec.Model, sessionID)}, nil
}

type claudeHandle struct {
	*cli
	cost float64 // of the last turn
	look bool
}

// Look leaves Claude Code only the tools that change nothing.
func (h *claudeHandle) Look(only bool) { h.look = only }

// LastCost is what Claude Code said the last turn cost, in US dollars.
func (h *claudeHandle) LastCost() float64 { return h.cost }

func (h *claudeHandle) Step(ctx context.Context, prompt string, onTool func(string)) (string, error) {
	var finalResult, failure string
	var textAccum strings.Builder
	h.cost = 0

	args := func(session, model string) []string {
		args := []string{"-p", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions"}
		if session != "" {
			args = append(args, "--resume", session)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, h.extraArgs...)
		if h.look { // the list ends at the next flag, so the prompt is not taken for a tool
			args = append(args, "--tools=Read,Glob,Grep,WebFetch,WebSearch", "--strict-mcp-config")
		}
		return append(args, prompt)
	}
	stderr, waitErr := h.run(ctx, args, func(line string) {
		if !strings.HasPrefix(line, "{") {
			textAccum.WriteString(line + "\n")
			return
		}
		var ev struct {
			Type      string  `json:"type"`
			SessionID string  `json:"session_id"`
			Result    string  `json:"result"`
			IsError   bool    `json:"is_error"`
			Subtype   string  `json:"subtype"`
			Cost      float64 `json:"total_cost_usd"`
			Message   struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
					Name string `json:"name"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		h.setSession(ev.SessionID)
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
			h.cost = ev.Cost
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
	})
	if errors.Is(waitErr, context.Canceled) {
		return "", waitErr
	}
	out := strings.TrimSpace(finalResult)
	if out == "" {
		out = strings.TrimSpace(textAccum.String())
	}
	if failure != "" {
		return "", stopped("Claude", "claude /login", failure)
	}
	if waitErr != nil && finalResult == "" { // died before finishing the turn
		return "", stopped("Claude", "claude /login", exitReason(stderr, out, waitErr))
	}
	return out, nil
}

// WorkDir is the folder a worker starts in: the one asked for, else the
// project's under baseFolder, and baseFolder if neither was asked for. One that
// is not there is an error: work must not land in another folder than the user
// said. It is always absolute, because a worker that is resumed later may start
// from somewhere else.
func WorkDir(baseFolder string, spec control.SpawnSpec) (string, error) {
	base := baseFolder
	if abs, err := filepath.Abs(base); err == nil { // the working directory if empty
		base = abs
	}
	for _, d := range []string{strings.TrimSpace(spec.Cwd), strings.TrimSpace(spec.Project)} {
		if d == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(filepath.ToSlash(d), "~/"); ok || d == "~" {
			if home, err := os.UserHomeDir(); err == nil {
				d = filepath.Join(home, strings.TrimPrefix(rest, "~"))
			}
		}
		for _, dir := range []string{filepath.Join(base, d), filepath.Join(base, "projects", d)} {
			if filepath.IsAbs(d) {
				dir = d
			}
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				return dir, nil
			}
		}
	}
	if d := cmp.Or(strings.TrimSpace(spec.Cwd), strings.TrimSpace(spec.Project)); d != "" {
		return "", fmt.Errorf("%w: %s", control.ErrNoFolder, d)
	}
	return base, nil
}
