package acp

import (
	"context"
	"io"
	"os"
	"os/exec"
	"sync"
)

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
		_ = p.r.Close()
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		err = p.cmd.Wait()
	})
	return err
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
		return nil, 0, err
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	return agent, pid, nil
}
