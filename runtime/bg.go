package axon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type bgShell struct {
	ID        string
	Command   string
	Dir       string
	PID       int
	StartedAt time.Time
	LogPath   string

	cmd     *exec.Cmd
	group   *processGroup
	logFile *os.File
	doneCh  chan struct{}

	mu         sync.Mutex
	exitCode   int
	exitNote   string
	finished   bool
	emptyPolls int

	readOffset int64

	logInfo os.FileInfo
}

type BackgroundShells struct {
	mu     sync.Mutex
	shells map[string]*bgShell
	next   int
	dir    string
	state  *shellState
}

// NewBackgroundShells creates an empty registry under the default log
// location. Agents constructed through New use NewBackgroundShellsAt with the
// configured location instead.
func NewBackgroundShells() *BackgroundShells {
	return NewBackgroundShellsAt(SessionConfig{}.BackgroundLogDir(os.Getpid()))
}

// NewBackgroundShellsAt creates an empty registry rooted at the given
// directory, falling back to the system temp directory when it cannot be
// created — a registry that cannot log is still more useful than a failed
// startup.
func NewBackgroundShellsAt(root string) *BackgroundShells {
	if err := os.MkdirAll(root, 0755); err != nil {
		root = os.TempDir()
	}

	dir, err := os.MkdirTemp(root, "shells-")
	if err != nil {
		dir = root
	}

	return &BackgroundShells{
		shells: map[string]*bgShell{},
		dir:    dir,
		state:  &shellState{dir: dir},
	}
}

// LogDir is the directory this registry writes shell logs to.
func (r *BackgroundShells) LogDir() string {
	return r.dir
}

func (r *BackgroundShells) start(room CommandRunner, command, workdir, traceparent string) (*bgShell, error) {
	r.mu.Lock()
	r.next++
	id := fmt.Sprintf("bash_%d", r.next)
	r.mu.Unlock()

	logPath := filepath.Join(r.dir, id+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, fmt.Errorf("create log: %w", err)
	}

	cmd := shellCommand(room, command, true)
	if workdir != "" {
		cmd.Dir = workdir
	}
	continueTrace(cmd, traceparent)

	dn, dnErr := os.Open(os.DevNull)
	if dnErr == nil {
		cmd.Stdin = dn
	}

	cmd.Stdout = logFile
	cmd.Stderr = logFile

	// New process group so we can SIGTERM the whole tree (servers often
	// spawn children — killing only the shell leaves them orphaned).
	err = enclose(room, cmd)
	var group *processGroup
	if err == nil {
		group, err = startManagedProcess(cmd)
	}
	if err != nil {
		if dn != nil {
			_ = dn.Close()
		}
		_ = logFile.Close()
		return nil, fmt.Errorf("start: %w", err)
	}

	// Once the child has started, the kernel has its own fd for /dev/null;
	// the parent handle is no longer needed and would leak a descriptor per
	// background spawn.
	if dn != nil {
		_ = dn.Close()
	}

	sh := &bgShell{
		ID:        id,
		Command:   command,
		Dir:       workdir,
		PID:       cmd.Process.Pid,
		StartedAt: time.Now(),
		LogPath:   logPath,
		cmd:       cmd,
		group:     group,
		logFile:   logFile,
		doneCh:    make(chan struct{}),
	}

	go sh.wait()

	r.mu.Lock()
	r.shells[id] = sh
	r.mu.Unlock()

	return sh, nil
}

func (s *bgShell) wait() { s.finish(s.cmd.Wait()) }

func (s *bgShell) finish(err error) {
	s.group.Close()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.finished = true

	if err == nil {
		s.exitCode = 0
		s.exitNote = "exited"
	} else if exitErr, ok := err.(*exec.ExitError); ok {
		s.exitCode = exitErr.ExitCode()

		s.exitNote = processExitNote(exitErr)
	} else {
		s.exitCode = -1
		s.exitNote = "wait error: " + err.Error()
	}

	_ = s.logFile.Close()
	close(s.doneCh)
}

// readNew returns bytes appended to the log since the last call. The offset
// is per-shell, persistent across calls within this axon run. Returning only
// the delta is the key behavior — without it, the agent rereads the full log
// every poll and spends linear-in-runtime tokens on a watcher.
//
// maxBytes caps the returned chunk; on overflow the tail is kept (most recent
// bytes) and the offset advances past the dropped bytes so the next call
// continues from "now," not from the middle of a backlog. truncated reports
// whether bytes were dropped, so the caller can label the result.
//
// If the underlying log is truncated or replaced, reading restarts from the
// beginning of the new file. File identity is tracked using device + inode
// because comparing size against readOffset alone cannot detect a replacement
// whose new contents happen to be larger than the old file.
func (s *bgShell) readNew(maxBytes int) (string, bool, error) {
	// Hold the lock for the entire read+advance so concurrent callers cannot
	// both read at the same offset and double-deliver the same bytes.
	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.Open(s.LogPath)
	if err != nil {
		return "", false, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return "", false, err
	}

	size := fi.Size()
	off := s.readOffset

	// Detect replacement of the log file.
	//
	// Size alone is insufficient. For example:
	//
	//     old file size = 10, readOffset = 10
	//     new file size = 30
	//
	// min(readOffset, size) would incorrectly start at byte 10 of the
	// completely new file. Device + inode identify whether this is still
	// the same filesystem object.
	if s.logInfo != nil && !os.SameFile(s.logInfo, fi) {
		off = 0
	}
	s.logInfo = fi

	// Same file, but shortened in place.
	//
	// The previous offset no longer refers to valid unread data, so restart
	// from the beginning of the truncated file.
	if size < off {
		off = 0
	}

	truncated := false

	// Seek past the backlog rather than reading it and throwing it away.
	// A watcher left running between two polls can append hundreds of
	// megabytes; reading that in full to return the last 32KB of it would
	// defeat the cap and could exhaust memory on its own.
	if maxBytes > 0 && size-off > int64(maxBytes) {
		off = size - int64(maxBytes)
		truncated = true
	}

	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", false, err
	}

	data := make([]byte, size-off)

	n, err := io.ReadFull(f, data)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", false, err
	}

	// Advance by what was actually read, not by size: the writer may have
	// appended since Stat, and those bytes belong to the next poll.
	s.readOffset = off + int64(n)

	return string(data[:n]), truncated, nil
}

// waitExit blocks until the shell exits, d passes, or ctx ends.
func (s *bgShell) waitExit(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.doneCh:
	case <-t.C:
	case <-ctx.Done():
	}
}

// waitFor blocks until the shell exits, until matches output after the read
// offset, d passes, or ctx ends. It reports whether until matched.
func (s *bgShell) waitFor(ctx context.Context, d time.Duration, until *regexp.Regexp) bool {
	if until == nil {
		s.waitExit(ctx, d)
		return false
	}
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if s.peekMatch(until) {
			return true
		}
		select {
		case <-s.doneCh:
			return s.peekMatch(until)
		case <-deadline.C:
			return false
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

// peekMatch reports whether output after the read offset matches re, without
// advancing the offset.
func (s *bgShell) peekMatch(re *regexp.Regexp) bool {
	s.mu.Lock()
	off := s.readOffset
	s.mu.Unlock()
	f, err := os.Open(s.LogPath)
	if err != nil {
		return false
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return false
	}
	data, _ := io.ReadAll(io.LimitReader(f, 4<<20))
	return re.Match(data)
}

func (s *bgShell) status() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.finished {
		return "running"
	}

	return fmt.Sprintf("%s (exit %d)", s.exitNote, s.exitCode)
}

// recordPoll tracks consecutive empty bash_output polls on a running shell so
// bashOutputNext can warn the agent to stop polling a hung process.
func (s *bgShell) recordPoll(hadOutput bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hadOutput {
		s.emptyPolls = 0
		return 0
	}
	s.emptyPolls++
	return s.emptyPolls
}

// kill sends SIGTERM to the process group, waits up to grace, then SIGKILL.
// Killing the whole group catches children spawned by sh -lc wrappers.
func (s *bgShell) kill(grace time.Duration) error {
	s.mu.Lock()

	if s.finished {
		s.mu.Unlock()
		return nil
	}

	s.mu.Unlock()
	_ = s.group.Terminate(false)

	select {
	case <-s.doneCh:
		return nil

	case <-time.After(grace):
		_ = s.group.Terminate(true)
		select {
		case <-s.doneCh:
			return nil
		case <-time.After(grace):
			return fmt.Errorf("process tree did not exit after termination")
		}
	}
}

// adopt moves a running foreground command into the background: its output so
// far is returned and written to the log, and later output goes to the log.
func (r *BackgroundShells) adopt(command, workdir string, cmd *exec.Cmd, group *processGroup, done <-chan error, buf *tailBuf) (*bgShell, string, error) {
	r.mu.Lock()
	r.next++
	id := fmt.Sprintf("bash_%d", r.next)
	r.mu.Unlock()
	logPath := filepath.Join(r.dir, id+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, "", err
	}
	sofar := buf.handOff(logFile)
	_, _ = logFile.WriteString(sofar)
	sh := &bgShell{ID: id, Command: command, Dir: workdir, PID: cmd.Process.Pid, StartedAt: time.Now().Add(-autoBackground),
		LogPath: logPath, cmd: cmd, group: group, logFile: logFile, doneCh: make(chan struct{}), readOffset: int64(len(sofar))}
	go func() { sh.finish(<-done) }()
	r.mu.Lock()
	r.shells[id] = sh
	r.mu.Unlock()
	return sh, sofar, nil
}

// listenPort finds an address a server printed that it listens on.
var listenPort = regexp.MustCompile(`(?i)(?:https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::\]|\[::1\]):|listening on[^\n]*?:|port[ =:]+)(\d{2,5})\b`)

func portNote(out string) string {
	if m := listenPort.FindAllStringSubmatch(out, -1); len(m) > 0 {
		return "it printed that it listens on :" + m[len(m)-1][1] + "; you can test it now. "
	}
	return ""
}

func formatAdopted(sh *bgShell, sofar string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "$ %s\n[moved to background after %d s: still running as %s]\n", sh.Command, int(autoBackground.Seconds()), sh.ID)
	if sofar = strings.TrimRight(ansiEscape.ReplaceAllString(sofar, ""), "\n"); sofar != "" {
		t, hidden := tailN(sofar, 40)
		if hidden > 0 {
			fmt.Fprintf(&b, "[%d earlier lines hidden]\n", hidden)
		}
		b.WriteString(t + "\n")
	} else {
		b.WriteString("(no output yet)\n")
	}
	fmt.Fprintf(&b, "next: %sdo other work, or call bash_output(%s) to wait for it (20 s; pass wait_seconds up to 300 to wait longer). It is stopped when the session ends, or with kill_shell(%s).\n", portNote(sofar), sh.ID, sh.ID)
	return b.String()
}

func (r *BackgroundShells) get(id string) (*bgShell, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	sh, ok := r.shells[id]
	return sh, ok
}

func (r *BackgroundShells) list() []*bgShell {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]*bgShell, 0, len(r.shells))

	for _, sh := range r.shells {
		out = append(out, sh)
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})

	return out
}

// BackgroundRunning reports whether a command the agent left running still runs.
func (a *Agent) BackgroundRunning() bool {
	if a.shells == nil {
		return false
	}
	for _, sh := range a.shells.list() {
		select {
		case <-sh.doneCh:
		default:
			return true
		}
	}
	return false
}

// KillAll terminates every live shell. Called on /new and on process exit so
// background servers do not outlive the session that started them.
func (r *BackgroundShells) KillAll() {
	var wg sync.WaitGroup

	for _, sh := range r.list() {
		wg.Add(1)

		go func(s *bgShell) {
			defer wg.Done()
			_ = s.kill(2 * time.Second)
		}(sh)
	}

	wg.Wait()
}

// formatBgStart renders the immediate response after spawning a background
// process. Mirrors the foreground exec format so output blocks look uniform.
func formatBgStart(sh *bgShell) string {
	var b strings.Builder

	fmt.Fprintf(&b, "$ %s &\n", sh.Command)

	if sh.Dir != "" {
		b.WriteString("dir: " + sh.Dir + "\n")
	}

	fmt.Fprintf(&b, "shell_id: %s\n", sh.ID)
	fmt.Fprintf(&b, "pid: %d\n", sh.PID)
	b.WriteString("status: running\n")
	b.WriteString("(use bash_output to read logs, kill_shell to stop)\n")

	return b.String()
}

// shellState is the state foreground commands carry between them; a registry
// built without a constructor carries none.
func (r *BackgroundShells) shellState() *shellState {
	if r == nil || r.state == nil {
		return &shellState{}
	}
	return r.state
}
