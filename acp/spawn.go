package acp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// leaveWithin is how long an agent that was hung up on may take to end.
const leaveWithin = 3 * time.Second

// lastWords keeps the end of what a program complained about, for the error
// when it does not start.
type lastWords struct {
	mu  sync.Mutex
	buf []byte
}

func (l *lastWords) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, b...)
	if over := len(l.buf) - 2000; over > 0 {
		l.buf = l.buf[over:]
	}
	return len(b), nil
}

func (l *lastWords) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(bytes.TrimSpace(l.buf))
}

type procPipe struct {
	r    io.ReadCloser
	w    io.WriteCloser
	cmd  *exec.Cmd
	once sync.Once
}

func (p *procPipe) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *procPipe) Write(b []byte) (int, error) { return p.w.Write(b) }

func (p *procPipe) Close() error {
	var err error
	p.once.Do(func() {
		_ = p.w.Close()
		// The closed pipe tells it to go; it gets a moment to put its things away.
		late := time.AfterFunc(leaveWithin, func() { _ = p.cmd.Process.Kill() })
		err = p.cmd.Wait()
		late.Stop()
		_ = p.r.Close()
	})
	return err
}

// Carry runs an ACP agent program for a window elsewhere: what the window says
// goes to the program and back, until the program ends. started reports that it
// runs, before anything is said. A window that leaves only ends the program's
// input, so it can finish its work.
func Carry(dir, bin string, args, env []string, started func() (io.ReadWriteCloser, error)) error {
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = dir, env
	noWindow(cmd)
	said := &lastWords{}
	cmd.Stderr = said
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	rw, err := started()
	if err != nil {
		_ = in.Close()
		_ = cmd.Wait()
		return err
	}
	go func() {
		_, _ = io.Copy(in, rw)
		_ = in.Close()
	}()
	if _, err := io.Copy(rw, out); err != nil {
		_, _ = io.Copy(io.Discard, out) // the window left; the work goes on
	}
	_ = rw.Close()
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%w: %s", err, said)
	}
	return nil
}

// Start launches an ACP agent program as a child process, connects over its
// stdin and stdout, and completes the initialize handshake.
func Start(ctx context.Context, dir, bin string, args, env []string, w Window) (*Agent, int, error) {
	cmd := exec.Command(bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	noWindow(cmd)
	said := &lastWords{}
	cmd.Stderr = said
	cmd.WaitDelay = time.Second // what it left running may hold its stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, 0, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, 0, err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return nil, 0, err
	}
	pp := &procPipe{r: out, w: in, cmd: cmd}
	agent, err := Dial(ctx, pp, w)
	if err != nil {
		_ = pp.Close()
		if words := said.String(); words != "" {
			err = fmt.Errorf("%w: %s", err, words)
		}
		return nil, 0, err
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	return agent, pid, nil
}
