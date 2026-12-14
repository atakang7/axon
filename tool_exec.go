package axon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// EXEC
// ---------------------------------------------------------------------------

const execDescription = `Run a shell command. Like a terminal: each command starts in the directory the previous one ended in (inside the workspace) and sees the variables earlier commands exported; the result's dir line says where it ran. Long output keeps its last tail_lines lines plus any error lines from the part cut off. Never pipe test or build commands through | tail or | head — bash already trims output via tail_lines, and piping buffers stdout so a hanging test times out with zero output. Pass timeout_seconds (e.g. 20) for tests that start servers or sockets.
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

			if p.RunInBackground {
				sh, err := shells.start(p.Command, resolvedDir)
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
var autoBackground = 10 * time.Second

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
			group.close()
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

	bgChild := false
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr, bgChild = nil, true
	}
	code := 0
	note := ""
	if runErr != nil {
		switch {
		// abandoned first: it follows a timeout or a cancel, and its note is
		// the one that explains the missing output
		case abandoned:
			code = -1
			note = "stopped; killed, but an escaped child still holds the output pipe — output may be incomplete (remove | tail/| head pipes and check for unclosed servers or sockets)"
		case runCtx.Err() == context.DeadlineExceeded:
			code = -1
			note = "timed out — remove any | tail or | head pipe so partial output is visible, use a shorter timeout (e.g. timeout: 20), and check for unclosed HTTP/SSE servers, timers, or sockets keeping the process alive"
		case ctx.Err() != nil:
			code = -1
			note = "cancelled"
		default:
			// an exit status, or (rarely) a failure reading the output,
			// which is reported in the result rather than lost
			code, note = -1, runErr.Error()
			var exitErr *exec.ExitError
			if errors.As(runErr, &exitErr) {
				code, note = exitErr.ExitCode(), ""
			}
		}
	}

	captured, dropped, errs, moreErr := buf.snapshot()
	captured = ansiEscape.ReplaceAllString(captured, "")
	if looksBinary(captured) {
		captured = fmt.Sprintf("[binary output, %d bytes, not shown: redirect it to a file or pipe it through xxd | head]", len(captured))
	}
	if code == 141 && note == "" {
		note = "SIGPIPE: a reader such as head closed the pipe early; usually harmless"
	}
	tailed, hidden := tailN(captured, p.TailLines)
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
	if note == "" && bgChild {
		note = "a background child still holds the output; its later output is not shown. Start servers with run_in_background"
	}
	if note == "" && looksLikeShellFilePatch(p.Command) {
		note = "use edit/write_file instead of shell sed/heredoc/python patches — cleaner, faster, no quoting bugs"
	}
	return formatExec(p.Command, cmd.Dir, code, p.ExpectedOutcome, tailed, dropped+hidden, false, note), nil
}

// errorPattern marks lines worth keeping from output a tail cut off. The cause
// of a failure is often printed first (the compiler's first error, the
// failing test's name) and the tail holds only the summary.
var errorPattern = regexp.MustCompile(`(?i)(\berror\b|\berr:|\bfail(ed|ure|s)?\b|\bpanic\b|exception|\bfatal\b|\bundefined\b|cannot |not found|traceback|^\s*at .+:\d+)`)

// errorKeywords holds a lowercase literal from every errorPattern branch.
// A line holding none of them cannot match, and finding them with
// bytes.Index is far faster than running the regex over every byte.
var errorKeywords = [][]byte{[]byte("error"), []byte("err:"), []byte("fail"), []byte("panic"), []byte("exception"), []byte("fatal"), []byte("undefined"), []byte("cannot "), []byte("not found"), []byte("traceback"), []byte("at ")}

// numberedErrorLines is errorLines as a list, its line numbers shifted by the
// lines dropped before out began.
func numberedErrorLines(out string, hidden, offset int) []string {
	if hidden <= 0 {
		return nil
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	var kept []string
	for i, line := range lines[:min(hidden, len(lines))] {
		if errorPattern.MatchString(line) {
			kept = append(kept, fmt.Sprintf("%d: %s", offset+i+1, truncateRunes(strings.TrimRight(line, "\r"), 400)))
		}
	}
	return kept
}

// maxRescuedLines bounds the error lines kept from hidden output.
const maxRescuedLines = 25

const bashOutputDescription = `Wait for a background shell and read its new output since the last read. Returns as soon as the shell exits or until matches, else after wait_seconds (default 20, up to 300). Pass wait_seconds: 0 to read without waiting.
  - until: optional regex; return as soon as new output matches it (e.g. "Running on|ERROR").
  - tail_lines: optional. Keep only the last N lines of the delta.
  - max_bytes: optional. Cap returned bytes (tail kept). Default ~32 KiB.`

func BashOutputTool(shells *BackgroundShells, lim Limits) Tool {
	return Tool{
		Name:        toolBashOutput,
		Description: bashOutputDescription,
		Schema: obj("object", props{
			"shell_id":     strSchema("Background shell handle, e.g. bash_1."),
			"wait_seconds": intSchema("Default 20, up to 300. Returns early when the shell exits or until matches. 0 reads without waiting."),
			"until":        strSchema("Optional regex. Return as soon as new output matches it."),
			"tail_lines":   intSchema("Optional. Keep only the last N lines of the new delta."),
			"max_bytes":    intSchema("Optional. Cap returned bytes (tail kept). Default ~32 KiB."),
		}, []string{"shell_id"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				ShellID   string `json:"shell_id"`
				TailLines int    `json:"tail_lines"`
				MaxBytes  int    `json:"max_bytes"`
				Wait      *int   `json:"wait_seconds"`
				Until     string `json:"until"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			sh, ok := shells.get(p.ShellID)
			if !ok {
				return "", fmt.Errorf("unknown shell_id: %s", p.ShellID)
			}
			wait := 20
			if p.Wait != nil {
				wait = max(0, min(*p.Wait, 30))
			}
			var until *regexp.Regexp
			if p.Until != "" {
				re, err := regexp.Compile(p.Until)
				if err != nil {
					return "", fmt.Errorf("until is not a valid regex: %v", err)
				}
				until = re
			}
			matched := false
			if wait > 0 {
				matched = sh.waitFor(ctx, time.Duration(wait)*time.Second, until)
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
			status := sh.status()
			fmt.Fprintf(&b, "shell_id: %s\nstatus: %s\n", sh.ID, status)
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
			emptyPolls := 0
			if status == "running" && wait > 0 {
				emptyPolls = sh.recordPoll(out != "")
			}
			b.WriteString(bashOutputNext(sh, status, out, wait, matched, p.Until, emptyPolls))
			return b.String(), nil
		},
	}
}

// shellFilePatchPattern matches common shell-based file editing/creation
// anti-patterns (sed -i, cat > file <<EOF, python - <<EOF) that should use
// edit or write_file instead.
var shellFilePatchPattern = regexp.MustCompile(`(?i)(\bsed\s+-i\b|\bcat\s+>>?\s*\S+\s*<<|\bpython3?\s+-\s*<<)`)

func looksLikeShellFilePatch(cmd string) bool {
	return shellFilePatchPattern.MatchString(cmd)
}

// bashOutputNext tells the agent what to do when the wait ended without the
// shell finishing.
func bashOutputNext(sh *bgShell, status, out string, wait int, matched bool, until string, emptyPolls int) string {
	switch {
	case matched:
		return "next: output matched " + strconv.Quote(until) + "; the shell is still running.\n"
	case status != "running":
		if strings.HasSuffix(status, "(exit 0)") {
			return ""
		}
		return "next: it failed; read the lines above for the cause before rerunning.\n"
	case wait == 0:
		return ""
	}
	if out == "" && emptyPolls >= 2 {
		return fmt.Sprintf("next: STILL RUNNING with 0 new output across %d consecutive polls — if it is writing files to disk rather than stdout, stop busy-polling bash_output/ls and finish all independent deliverables/scripts first; if it is truly hung/blocked, call kill_shell(%s) and isolate a minimal repro.\n", emptyPolls, sh.ID)
	}
	n := "next: still running after " + strconv.Itoa(wait) + " s. " + portNote(out)
	if out == "" {
		n += "It printed nothing in that time; if it should have, it may be waiting on input, a lock or the network. "
	}
	if wait < 30 {
		n += "Do other independent work (write remaining files/scripts) while " + sh.ID + " runs instead of polling; call bash_output(" + sh.ID + ", wait_seconds=30) only when you need its output, "
	} else {
		n += "Do other independent work while " + sh.ID + " runs, or call bash_output(" + sh.ID + ") only when you need its output, "
	}
	return n + "or kill_shell(" + sh.ID + ") to stop it.\n"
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

// tailBuf keeps the last limit bytes of a command's output, cut at line
// boundaries. Lines that scroll out of it are counted, and the ones that look
// like errors are kept, so a long build's first error and its final summary
// both survive however much it prints in between.
type tailBuf struct {
	mu      sync.Mutex
	limit   int
	tail    []byte
	partial []byte // start of a dropped line whose end is still in tail
	dropped int    // complete lines dropped
	errs    []string
	moreErr bool
	sink    io.Writer // once a command moves to the background, its output also goes here
}

// handOff sends all later output to w as well and returns what was printed so far.
func (b *tailBuf) handOff(w io.Writer) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sink = w
	return string(b.tail)
}

func (b *tailBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sink != nil {
		_, _ = b.sink.Write(p)
	}
	b.tail = append(b.tail, p...)
	if len(b.tail) <= b.limit {
		return len(p), nil
	}
	cut := len(b.tail) - b.limit
	if i := bytes.IndexByte(b.tail[cut:], '\n'); i >= 0 {
		cut += i + 1
	}
	b.drop(b.tail[:cut])
	b.tail = append(make([]byte, 0, b.limit+len(p)), b.tail[cut:]...)
	return len(p), nil
}

// drop counts the complete lines in d and rescues the error-looking ones.
// The regex runs once over the whole chunk, not once per line: per-line
// matching made a 2M-line build log take over 20s on Linux.
func (b *tailBuf) drop(d []byte) {
	last := bytes.LastIndexByte(d, '\n')
	if last < 0 {
		b.keepPartial(d)
		return
	}
	chunk := d[:last+1]
	if len(b.partial) > 0 {
		chunk = append(append([]byte(nil), b.partial...), chunk...)
		b.partial = b.partial[:0]
	}
	base := b.dropped
	b.dropped += bytes.Count(chunk, []byte{'\n'})
	if !b.moreErr {
		b.rescue(chunk, base)
	}
	b.keepPartial(d[last+1:])
}

// rescue keeps the error-looking lines of chunk, which starts at line base+1.
func (b *tailBuf) rescue(chunk []byte, base int) {
	lower := bytes.ToLower(chunk)
	var starts []int
	for _, kw := range errorKeywords {
		for off := 0; off < len(lower); {
			i := bytes.Index(lower[off:], kw)
			if i < 0 {
				break
			}
			pos := off + i
			starts = append(starts, bytes.LastIndexByte(lower[:pos], '\n')+1)
			// chunk ends with a newline, so there is always a next one
			off = pos + bytes.IndexByte(lower[pos:], '\n') + 1
		}
	}
	slices.Sort(starts)
	starts = slices.Compact(starts)
	line, at := base+1, 0
	for _, start := range starts {
		line += bytes.Count(chunk[at:start], []byte{'\n'})
		at = start
		stop := start + bytes.IndexByte(chunk[start:], '\n')
		text := strings.TrimRight(string(chunk[start:stop]), "\r")
		if !errorPattern.MatchString(text) {
			continue
		}
		if len(b.errs) >= maxRescuedLines {
			b.moreErr = true
			return
		}
		b.errs = append(b.errs, fmt.Sprintf("%d: %s", line, truncateRunes(text, 400)))
	}
}

func (b *tailBuf) keepPartial(d []byte) {
	if len(b.partial) < 4096 {
		b.partial = append(b.partial, d[:min(len(d), 4096-len(b.partial))]...)
	}
}

// snapshot returns the kept tail, how many whole lines were dropped before
// it, and the error lines among them. Safe while writes are still arriving.
func (b *tailBuf) snapshot() (string, int, []string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.tail), b.dropped, append([]string(nil), b.errs...), b.moreErr
}

// looksBinary reports output that is not text: a NUL byte, or more than one
// byte in ten that is not valid UTF-8 or is a control character.
func looksBinary(s string) bool {
	if strings.IndexByte(s, 0) >= 0 {
		return true
	}
	bad := 0
	for _, r := range s {
		if r == utf8.RuneError || (r < 0x20 && r != '\n' && r != '\r' && r != '\t' && r != 0x1b) {
			bad++
		}
	}
	return bad*10 > len(s) && len(s) > 0
}

// ansiEscape matches terminal colour and cursor codes, which only cost tokens.
var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\x5c)`)
