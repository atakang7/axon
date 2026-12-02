package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// EXEC
// ---------------------------------------------------------------------------

const execDescription = `Run a shell command. Like a terminal: each command starts in the directory the previous one ended in (inside the workspace) and sees the variables earlier commands exported; the result's dir line says where it ran. Long output keeps its last tail_lines lines plus any error lines from the part cut off.
Set run_in_background=true for any command that *might* wait — servers, watchers, HTTP clients (curl/wget against any service, including ones you just started), database clients, anything reading stdin or a socket, anything connecting to a host you don't fully control. The rule is the chance of hanging, not the certainty: if you'd be surprised by either outcome, go background. Foreground is for commands you know terminate on their own (build, vet, test, format, file I/O, deterministic CPU work). Background returns a shell_id immediately; use bash_output to read logs and kill_shell to stop.
Stdin is always /dev/null — interactive commands (prompts, REPLs, password reads) WILL hang. Use non-interactive flags (-y, --yes, --non-interactive) instead.`

type execInput struct {
	Command         string `json:"command"`
	TailLines       int    `json:"tail_lines"`
	ExpectedOutcome string `json:"expected_outcome"`
	Dir             string `json:"dir"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
	RunInBackground bool   `json:"run_in_background"`
}

func parseAndValidateExecInput(raw json.RawMessage, ws Workspace, lim Limits) (*execInput, string, error) {
	var p execInput
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, "", err
	}

	resolvedDir := ws.Dir()
	if strings.TrimSpace(p.Dir) != "" {
		resolvedDir = ws.ResolvePath(p.Dir)
	}

	if strings.TrimSpace(p.Command) == "" {
		return nil, "", fmt.Errorf("command is required")
	}

	// A missing tail_lines used to be an error, which cost a whole model
	// request to say nothing the default could not.
	if p.TailLines <= 0 {
		p.TailLines = lim.ExecTailLines
		if p.TailLines <= 0 {
			p.TailLines = DefaultLimits().ExecTailLines
		}
	}

	if max := lim.ExecMaxTailLines; p.TailLines > max {
		p.TailLines = max
	}

	if p.TimeoutSeconds <= 0 {
		p.TimeoutSeconds = int(lim.ExecTimeout.Seconds())
	}

	if max := int(lim.ExecMaxTimeout.Seconds()); p.TimeoutSeconds > max {
		p.TimeoutSeconds = max
	}

	return &p, resolvedDir, nil
}

func ExecTool(ws Workspace, shells *BackgroundShells, lim Limits) Tool {
	return Tool{
		Name:        toolExec,
		Description: execDescription,
		Schema: obj("object", props{
			"command":           strSchema("Shell command."),
			"tail_lines":        intSchema(fmt.Sprintf("Last N lines to keep. Default %d. Ignored when run_in_background=true.", lim.ExecTailLines)),
			"expected_outcome":  strSchema("What success looks like. Optional but enables structured failure diagnosis."),
			"dir":               strSchema("Optional working directory override."),
			"timeout_seconds":   intSchema(fmt.Sprintf("Default %d. Ignored when run_in_background=true.", int(lim.ExecTimeout.Seconds()))),
			"run_in_background": boolSchema("Spawn detached and return a shell_id immediately. Use for servers, watchers, anything long-running. Default false."),
		}, []string{"command"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			p, resolvedDir, err := parseAndValidateExecInput(raw, ws, lim)
			if err != nil {
				return "", err
			}

			state := shells.shellState()
			if strings.TrimSpace(p.Dir) == "" {
				resolvedDir = state.startDir(ws.Dir())
			}

			if p.RunInBackground {
				sh, err := shells.start(p.Command, resolvedDir)
				if err != nil {
					return "", err
				}
				return formatBgStart(sh), nil
			}

			display := p.Command
			p.Command = state.wrap(p.Command)
			out, err := runForegroundProcess(ctx, p, resolvedDir, lim.ExecOutputBytes, lim.ExecKillGrace)
			if err != nil {
				return "", err
			}
			out = "$ " + display + strings.TrimPrefix(out, "$ "+p.Command)
			if ended := state.settle(resolvedDir, ws.Dir()); ended != "" {
				out += "\n[now in " + ended + "; the next command starts here]"
			}
			return out, nil
		},
	}
}

// runForegroundProcess runs one command to completion. killGrace bounds how
// long a killed command's output copier is waited on before it is abandoned
// and whatever was captured is returned.
func runForegroundProcess(ctx context.Context, p *execInput, resolvedDir string, outputBytes int, killGrace time.Duration) (string, error) {
	if killGrace <= 0 {
		killGrace = DefaultLimits().ExecKillGrace
	}

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(p.TimeoutSeconds)*time.Second)
	defer cancel()

	cmd := foregroundShellCommand(p.Command)
	if resolvedDir != "" {
		cmd.Dir = resolvedDir
	}
	if dn, err := os.Open(os.DevNull); err == nil {
		cmd.Stdin = dn
		defer dn.Close()
	}

	buf := &limitBuf{limit: outputBytes}
	cmd.Stdout = buf
	cmd.Stderr = buf

	group, err := startManagedProcess(cmd)
	if err != nil {
		return "", err
	}
	defer group.close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var runErr error
	abandoned := false
	select {
	case runErr = <-done:
	case <-runCtx.Done():
		_ = group.terminate(true)
		// Do not wait on Wait indefinitely. Because Stdout is an io.Writer
		// rather than a file, os/exec pipes the output through a copier
		// goroutine, and Wait blocks until that copier sees EOF. A grandchild
		// that escaped the process group (anything calling setsid, or a
		// daemonising server) still holds the write end open, so EOF never
		// arrives and Wait never returns. Blocking here would hang the turn
		// forever with no way out but killing the agent.
		select {
		case runErr = <-done:
		case <-time.After(killGrace):
			abandoned = true
			runErr = fmt.Errorf("killed, but a child process is still holding the output pipe open")
		}
	}

	code := 0
	note := ""
	if runErr != nil {
		switch {
		case runCtx.Err() == context.DeadlineExceeded:
			code = -1
			note = "timed out"
		case abandoned:
			code = -1
			note = "timed out; killed, but an escaped child still holds the output pipe — output may be incomplete"
		case ctx.Err() != nil:
			code = -1
			note = "cancelled"
		default:
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				return "", runErr
			}
		}
	}

	captured, truncated := buf.snapshot()
	tailed, hidden := tailN(captured, p.TailLines)
	if hidden > 0 {
		if rescued := errorLines(captured, hidden); rescued != "" {
			tailed = rescued + "\n[tail]\n" + tailed
		}
	}
	return formatExec(p.Command, cmd.Dir, code, p.ExpectedOutcome, tailed, hidden, truncated, note), nil
}

// errorPattern marks lines worth keeping from output a tail cut off. The cause
// of a failure is often printed first (the compiler's first error, the
// failing test's name) and the tail holds only the summary.
var errorPattern = regexp.MustCompile(`(?i)(\berror\b|\berr:|\bfail(ed|ure|s)?\b|\bpanic\b|exception|\bfatal\b|\bundefined\b|cannot |not found|traceback|^\s*at .+:\d+)`)

// maxRescuedLines bounds the error lines kept from hidden output.
const maxRescuedLines = 25

// errorLines returns the error lines among the first hidden lines of out,
// numbered, or "" when there are none.
func errorLines(out string, hidden int) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if hidden > len(lines) {
		hidden = len(lines)
	}
	var kept []string
	for i, line := range lines[:hidden] {
		if !errorPattern.MatchString(line) {
			continue
		}
		if len(kept) == maxRescuedLines {
			kept = append(kept, "[more error lines hidden]")
			break
		}
		kept = append(kept, fmt.Sprintf("%d: %s", i+1, truncateRunes(line, 400)))
	}
	if len(kept) == 0 {
		return ""
	}
	return "[error lines from the hidden part]\n" + strings.Join(kept, "\n")
}

const bashOutputDescription = `Read new output from a background shell since the last read. Status is "running" or the exit summary. Returns only the delta. To wait for a command to finish, call it once with wait_seconds instead of polling: it returns as soon as the shell exits, or when the wait ends.
  - wait_seconds: optional, up to 300. Block until the shell exits or this many seconds pass.
  - tail_lines: optional. Keep only the last N lines of the delta. Useful for chatty servers.
  - max_bytes: optional. Cap returned bytes (tail kept). Default ~32 KiB; offset still advances past dropped bytes so the next call continues from "now."`

func BashOutputTool(shells *BackgroundShells, lim Limits) Tool {
	return Tool{
		Name:        toolBashOutput,
		Description: bashOutputDescription,
		Schema: obj("object", props{
			"shell_id":     strSchema("Background shell handle, e.g. bash_1."),
			"tail_lines":   intSchema("Optional. Keep only the last N lines of the new delta."),
			"max_bytes":    intSchema("Optional. Cap returned bytes (tail kept). Default ~32 KiB."),
			"wait_seconds": intSchema("Optional, up to 300. Block until the shell exits or this many seconds pass; use it instead of polling."),
		}, []string{"shell_id"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				ShellID   string `json:"shell_id"`
				TailLines int    `json:"tail_lines"`
				MaxBytes  int    `json:"max_bytes"`
				Wait      int    `json:"wait_seconds"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			sh, ok := shells.get(p.ShellID)
			if !ok {
				return "", fmt.Errorf("unknown shell_id: %s", p.ShellID)
			}
			if p.Wait > 0 {
				sh.waitExit(ctx, time.Duration(min(p.Wait, 300))*time.Second)
			}
			cap := p.MaxBytes
			if cap <= 0 {
				cap = lim.BashOutputMaxBytes
			}
			out, byteTrunc, err := sh.readNew(cap)
			if err != nil {
				return "", err
			}
			lineTrunc := 0
			if p.TailLines > 0 && out != "" {
				out, lineTrunc = tailN(out, p.TailLines)
			}
			var b strings.Builder
			fmt.Fprintf(&b, "shell_id: %s\nstatus: %s\n", sh.ID, sh.status())
			if byteTrunc {
				b.WriteString("[earlier delta bytes dropped at max_bytes — log offset still advanced]\n")
			}
			if lineTrunc > 0 {
				fmt.Fprintf(&b, "[%d earlier delta lines dropped at tail_lines]\n", lineTrunc)
			}
			if out == "" {
				b.WriteString("(no new output)\n")
			} else {
				b.WriteString("---\n")
				b.WriteString(out)
				if !strings.HasSuffix(out, "\n") {
					b.WriteString("\n")
				}
			}
			return b.String(), nil
		},
	}
}

const killShellDescription = `Stop a background shell (SIGTERM, then SIGKILL after grace). Always kill servers you started — sessions do not leak processes, but cleaning up early frees ports.`

func KillShellTool(shells *BackgroundShells, lim Limits) Tool {
	return Tool{
		Name:        toolKillShell,
		Description: killShellDescription,
		Schema: obj("object", props{
			"shell_id": strSchema("Background shell handle, e.g. bash_1."),
		}, []string{"shell_id"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				ShellID string `json:"shell_id"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			sh, ok := shells.get(p.ShellID)
			if !ok {
				return "", fmt.Errorf("unknown shell_id: %s", p.ShellID)
			}
			if err := sh.kill(lim.ExecKillGrace); err != nil {
				return "", err
			}
			return fmt.Sprintf("shell_id: %s\nstatus: %s\n", sh.ID, sh.status()), nil
		},
	}
}

func tailN(s string, n int) (string, int) {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) <= n {
		return s, 0
	}
	return strings.Join(lines[len(lines)-n:], "\n"), len(lines) - n
}

func formatExec(command, dir string, code int, expected, out string, hidden int, truncated bool, note string) string {
	var b strings.Builder
	b.WriteString("$ " + command + "\n")
	if dir != "" {
		b.WriteString("dir: " + dir + "\n")
	}
	if expected != "" {
		b.WriteString("expected: " + expected + "\n")
	}
	fmt.Fprintf(&b, "exit_code: %d", code)
	if note != "" {
		b.WriteString(" (" + note + ")")
	}
	b.WriteString("\n")
	if hidden > 0 {
		fmt.Fprintf(&b, "[%d earlier lines hidden]\n", hidden)
	}
	if strings.TrimSpace(out) != "" {
		b.WriteString(strings.TrimRight(out, "\n"))
	}
	if truncated {
		b.WriteString("\n[output truncated at byte limit]")
	}
	return b.String()
}
