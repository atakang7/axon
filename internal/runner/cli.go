package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/proctree"
)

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
func (c *cli) Configure(patch control.ConfigPatch) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if patch.Model != nil {
		c.model = control.NormalizeModel(*patch.Model)
	}
	return nil
}

func (c *cli) Close() error {
	return nil
}

// run is one turn: args builds the command line, and line gets each line the
// CLI prints. It returns what the CLI wrote to stderr and how it exited, or
// context.Canceled when the turn was stopped.
func (c *cli) run(ctx context.Context, args func(session, model string) []string, line func(string)) (string, error) {
	c.mu.Lock()
	cmd := proctree.Command(ctx, c.bin, args(c.session, c.model)...)
	cmd.Dir = c.cwd
	var stderr bytes.Buffer
	out := &lineWriter{line: line}
	cmd.Stdout, cmd.Stderr = out, &stderr
	if err := cmd.Start(); err != nil {
		c.mu.Unlock()
		return "", err
	}
	c.pid = cmd.Process.Pid
	c.mu.Unlock()
	defer running.Load().Add(c.pid)()

	err := cmd.Wait()
	if ctx.Err() != nil {
		return "", context.Canceled
	}
	out.flush()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return stderr.String(), err
}

// running keeps which agents run now, once EndLeftovers was told where.
var running atomic.Pointer[proctree.List]

// EndLeftovers ends the agents a killed or crashed axon left running, and from
// here on keeps those of this one in file. Two agents would else work on the
// same files, one of them unseen.
func EndLeftovers(file string) { running.Store(proctree.Reopen(file)) }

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

var signedOut = regexp.MustCompile(`(?i)(^|\s)/login($|\W?(\s|$))|codex login|invalid api key|not (logged|signed) in|401 unauthorized`)

// stopped is why an agent could not finish, for someone who may be reading it
// on a phone: what only they can put right is said as what to do.
func stopped(name, login, why string) error {
	if signedOut.MatchString(why) {
		return fmt.Errorf("%s is signed out on this computer. Run %q there to sign in", name, login)
	}
	return errors.New(strings.ToLower(name) + ": " + why)
}
