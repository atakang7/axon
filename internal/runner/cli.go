package runner

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// leftBehind is how long a finished CLI's output may stay open. A program it
// left running holds it, and must not hold the turn.
const leftBehind = time.Second

// cli is an agent that is a command-line program: one process for each turn,
// one JSON event on each line it prints. Claude and Codex differ only in their
// arguments and events.
type cli struct {
	bin       string
	cwd       string
	extraArgs []string

	mu      sync.Mutex
	session string // the CLI's own id for the conversation, to resume it with
	model   string
	pid     int
	stop    func() // ends the running turn, nil at rest
}

// newCLI prepares a CLI. A "worker-…" id is axon's own, not one to resume.
func newCLI(bin, cwd string, extra []string, model, sessionID string) *cli {
	c := &cli{bin: bin, cwd: cwd, extraArgs: append([]string(nil), extra...), model: model}
	if !strings.HasPrefix(sessionID, "worker-") {
		c.session = strings.TrimSpace(sessionID)
	}
	return c
}

// RunnerSessionID is the id a later process resumes this conversation with.
func (c *cli) RunnerSessionID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

func (c *cli) setSession(id string) {
	if id != "" {
		c.mu.Lock()
		c.session = id
		c.mu.Unlock()
	}
}

func (c *cli) PID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pid
}

// Interrupt ends the running turn and every program it started. It reports
// whether there was one.
func (c *cli) Interrupt() bool {
	c.mu.Lock()
	stop := c.stop
	c.mu.Unlock()
	if stop == nil {
		return false
	}
	stop()
	return true
}

func (c *cli) Configure(patch control.ConfigPatch) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if patch.Model != nil {
		c.model = control.NormalizeModel(*patch.Model)
	}
	return nil
}

func (c *cli) Close() error {
	c.Interrupt()
	return nil
}

// run is one turn: args builds the command line, and line gets each line the
// CLI prints. It returns what the CLI wrote to stderr and how it exited, or
// context.Canceled when the turn was stopped.
func (c *cli) run(ctx context.Context, args func(session, model string) []string, line func(string)) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	c.mu.Lock()
	cmd := exec.CommandContext(ctx, c.bin, args(c.session, c.model)...)
	cmd.Dir = c.cwd
	cmd.WaitDelay = leftBehind
	configureCmdGroup(cmd)
	kill := sync.OnceFunc(func() { killCmdTree(cmd) })
	cmd.Cancel = func() error { kill(); return nil }
	var stderr bytes.Buffer
	out := &lineWriter{line: line}
	cmd.Stdout, cmd.Stderr = out, &stderr
	if err := cmd.Start(); err != nil {
		c.mu.Unlock()
		return "", err
	}
	c.pid = cmd.Process.Pid
	c.stop = func() { kill(); cancel() }
	c.mu.Unlock()

	err := cmd.Wait()
	c.mu.Lock()
	c.stop = nil
	c.mu.Unlock()
	if ctx.Err() != nil {
		return "", context.Canceled
	}
	out.flush()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return stderr.String(), err
}

// lineWriter hands on whole lines, however long, without blanks around them.
type lineWriter struct {
	line func(string)
	part []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.part = append(w.part, p...)
			return n, nil
		}
		w.part = append(w.part, p[:i]...)
		p = p[i+1:]
		w.flush()
	}
}

func (w *lineWriter) flush() {
	s := strings.TrimSpace(string(w.part))
	w.part = w.part[:0]
	if s != "" {
		w.line(s)
	}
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
