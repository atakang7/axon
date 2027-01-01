package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// EXEC
// ---------------------------------------------------------------------------

const execDescription = `Run a shell command in the workspace; cwd and exported variables carry over between calls. Output is the tail (plus error lines). Run builds and tests in the foreground; set run_in_background=true only for servers/watchers that stay open. Stdin is empty: use non-interactive flags.`

type execInput struct {
	Command         string `json:"command"`
	TailLines       int    `json:"tail_lines"`
	ExpectedOutcome string `json:"expected_outcome"`
	Dir             string `json:"dir"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
	RunInBackground bool   `json:"run_in_background"`
}

// trailingTailPipe matches a redundant trailing "| tail -N" or "| tail -n N"
// on a foreground command. Unwrapping it into TailLines eliminates pipe
// buffering so hanging commands stream partial output before timing out, while
// still keeping the exact last N lines plus rescued error lines.
var trailingTailPipe = regexp.MustCompile(`^(.*?)\s*\|\s*tail\s+(?:-n\s*|-)?(\d+)\s*$`)

func unwrapTrailingTailPipe(cmd string) (string, int, bool) {
	m := trailingTailPipe.FindStringSubmatch(strings.TrimSpace(cmd))
	if m == nil {
		return cmd, 0, false
	}
	prefix := strings.TrimSpace(m[1])
	if prefix == "" || strings.HasSuffix(prefix, "|") {
		return cmd, 0, false
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n <= 0 {
		return cmd, 0, false
	}
	return prefix, n, true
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

	if !p.RunInBackground {
		if unwrapped, n, ok := unwrapTrailingTailPipe(p.Command); ok {
			p.Command = unwrapped
			if p.TailLines <= 0 || n < p.TailLines {
				p.TailLines = n
			}
		}
	}

	// A missing tail_lines used to be an error, which cost a whole model
	// request to say nothing the default could not.
	if p.TailLines <= 0 {
		p.TailLines = lim.ExecTailLines
		if p.TailLines <= 0 {
			p.TailLines = DefaultLimits().ExecTailLines
		}
	}

	if max := lim.ExecMaxTailLines; max > 0 && p.TailLines > max {
		p.TailLines = max
	}

	if p.TimeoutSeconds <= 0 {
		p.TimeoutSeconds = int(lim.ExecTimeout.Seconds())
		if p.TimeoutSeconds <= 0 {
			p.TimeoutSeconds = int(DefaultLimits().ExecTimeout.Seconds())
		}
	}

	if max := int(lim.ExecMaxTimeout.Seconds()); max > 0 && p.TimeoutSeconds > max {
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

			if r := runnerOf(ws); r != nil {
				if err := r.AllowPath(resolvedDir, false); err != nil {
					return "", err
				}
				res, err := r.Run(ctx, RunRequest{
					Command: p.Command,
					Dir:     resolvedDir,
					Timeout: time.Duration(p.TimeoutSeconds) * time.Second,
				})
				if err != nil {
					return "", err
				}
				out := fmt.Sprintf("$ %s\n%s", p.Command, strings.TrimRight(res.Output, "\r\n"))
				if res.ExitCode != 0 {
					out += fmt.Sprintf("\n[exit %d]", res.ExitCode)
				}
				return out, nil
			}

			if p.RunInBackground {
				sh, err := shells.start(p.Command, resolvedDir, Traceparent(ctx))
				if err != nil {
					return "", err
				}
				return formatBgStart(sh), nil
			}

			display := p.Command
			p.Command = state.wrap(p.Command)
			out, err := runForeground(ctx, p, resolvedDir, lim.ExecOutputBytes, lim.ExecKillGrace, shells, display)
			if err != nil {
				return "", err
			}
			if strings.HasPrefix(out, "$ "+display+"\n[moved to background") {
				return out, nil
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
	return runForeground(ctx, p, resolvedDir, outputBytes, killGrace, nil, "")
}

// autoBackground is how long a command runs in the foreground before it moves
// to the background and the agent gets its turn back.
var autoBackground = 25 * time.Second

func runForeground(ctx context.Context, p *execInput, resolvedDir string, outputBytes int, killGrace time.Duration, shells *BackgroundShells, display string) (string, error) {
	if killGrace <= 0 {
		killGrace = DefaultLimits().ExecKillGrace
	}

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(p.TimeoutSeconds)*time.Second)
	defer cancel()

	cmd := foregroundShellCommand(p.Command)
	// A command that leaves a child running in the background (cmd &) would
	// otherwise block here until that child exits, since it inherits the
	// output pipe. Once the shell itself exits, wait this long and move on.
	cmd.WaitDelay = 2 * time.Second
	if resolvedDir != "" {
		cmd.Dir = resolvedDir
	}
	continueTrace(cmd, Traceparent(ctx))
	if dn, err := os.Open(os.DevNull); err == nil {
		cmd.Stdin = dn
		defer dn.Close()
	}

	buf := &tailBuf{limit: outputBytes}
	cmd.Stdout = buf
	cmd.Stderr = buf

	group, err := startManagedProcess(cmd)
	if err != nil {
		return "", err
	}
	adopted := false
	defer func() {
		if !adopted {
			group.Close()
		}
	}()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var bgC <-chan time.Time
	if shells != nil && autoBackground < time.Duration(p.TimeoutSeconds)*time.Second {
		t := time.NewTimer(autoBackground)
		defer t.Stop()
		bgC = t.C
	}

	var runErr error
	abandoned := false
	select {
	case <-bgC:
		sh, sofar, err := shells.adopt(display, cmd.Dir, cmd, group, done, buf)
		if err == nil {
			adopted = true
			return formatAdopted(sh, sofar), nil
		}
		runErr = <-done
	case runErr = <-done:
	case <-runCtx.Done():
		runErr, abandoned = killAndWait(group, done, killGrace)
	}

	bgChild := false
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr, bgChild = nil, true
	}
	code, note := exitStatus(ctx, runCtx, runErr, abandoned)
	if code == 141 && note == "" {
		note = "SIGPIPE: a reader such as head closed the pipe early; usually harmless"
	}
	tailed, hidden := visibleOutput(buf, p.TailLines)
	if note == "" && bgChild {
		note = "a background child still holds the output; its later output is not shown. Start servers with run_in_background"
	}
	if note == "" && looksLikeShellFilePatch(p.Command) {
		note = "use edit/write_file instead of shell sed/heredoc/python patches — cleaner, faster, no quoting bugs"
	}
	return formatExec(p.Command, cmd.Dir, code, p.ExpectedOutcome, tailed, hidden, false, note), nil
}

// killAndWait stops the command's process group and gives it grace to exit.
// abandoned reports that a child outlived the kill and still holds the output.
func killAndWait(group *processGroup, done <-chan error, grace time.Duration) (err error, abandoned bool) {
	_ = group.Terminate(true)
	// Do not wait on Wait indefinitely. Because Stdout is an io.Writer
	// rather than a file, os/exec pipes the output through a copier
	// goroutine, and Wait blocks until that copier sees EOF. A grandchild
	// that escaped the process group (anything calling setsid, or a
	// daemonising server) still holds the write end open, so EOF never
	// arrives and Wait never returns. Blocking here would hang the turn
	// forever with no way out but killing the agent.
	select {
	case err := <-done:
		return err, false
	case <-time.After(grace):
		return fmt.Errorf("killed, but a child process is still holding the output pipe open"), true
	}
}

// exitStatus is the exit code the model sees, and a note when the command did
// not simply exit.
func exitStatus(ctx, runCtx context.Context, runErr error, abandoned bool) (code int, note string) {
	switch {
	case runErr == nil:
		return 0, ""
	// abandoned first: it follows a timeout or a cancel, and its note is
	// the one that explains the missing output
	case abandoned:
		return -1, "stopped; killed, but an escaped child still holds the output pipe — output may be incomplete (remove | tail/| head pipes and check for unclosed servers or sockets)"
	case runCtx.Err() == context.DeadlineExceeded:
		return -1, "timed out — remove any | tail or | head pipe so partial output is visible, use a shorter timeout (e.g. timeout: 20), and check for unclosed HTTP/SSE servers, timers, or sockets keeping the process alive"
	case ctx.Err() != nil:
		return -1, "cancelled"
	default:
		// an exit status, or (rarely) a failure reading the output,
		// which is reported in the result rather than lost
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return exitErr.ExitCode(), ""
		}
		return -1, runErr.Error()
	}
}

// visibleOutput is the captured tail the model sees, led by error lines rescued
// from the part it does not. hidden counts the lines left out.
func visibleOutput(buf *tailBuf, tailLines int) (text string, hidden int) {
	captured, dropped, errs, moreErr := buf.snapshot()
	captured = ansiEscape.ReplaceAllString(captured, "")
	if looksBinary(captured) {
		captured = fmt.Sprintf("[binary output, %d bytes, not shown: redirect it to a file or pipe it through xxd | head]", len(captured))
	}
	tailed, hidden := tailN(captured, tailLines)
	errs = append(errs, numberedErrorLines(captured, hidden, dropped)...)
	if len(errs) > maxRescuedLines {
		errs, moreErr = errs[:maxRescuedLines], true
	}
	if moreErr {
		errs = append(errs, "[more error lines hidden]")
	}
	if len(errs) > 0 {
		tailed = "[error lines from the hidden part]\n" + strings.Join(errs, "\n") + "\n[tail]\n" + tailed
	}
	return tailed, dropped + hidden
}

// shellFilePatchPattern matches common shell-based file editing/creation
// anti-patterns (sed -i, cat > file <<EOF, python - <<EOF) that should use
// edit or write_file instead.
var shellFilePatchPattern = regexp.MustCompile(`(?i)(\bsed\s+-i\b|\bcat\s+>>?\s*\S+\s*<<|\bpython3?\s+-\s*<<)`)

func looksLikeShellFilePatch(cmd string) bool {
	return shellFilePatchPattern.MatchString(cmd)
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
