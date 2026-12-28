package axon

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/env"
)

// env_programs.go: a command given a name belongs to the machine it runs on.
// It goes on when this agent ends, and any agent can come back to it.

func (e *Envs) programs() *env.Client {
	e.foundMu.Lock()
	defer e.foundMu.Unlock()
	if e.house == nil {
		e.house = &env.Client{Net: &env.Tailnet{}}
	}
	return e.house
}

// startNamed runs command under a name, in this project.
func (e *Envs) startNamed(ctx context.Context, machine, name, command, dir string) (string, error) {
	p := env.Program{Command: command}
	dir = e.relativeDir(dir)
	at := e.place(ctx)
	switch {
	case filepath.IsAbs(dir):
		p.Path = dir
	case at != nil:
		p.Share, p.Path = at.ID, strings.TrimPrefix(at.Path+"/"+filepath.ToSlash(dir), "./")
		p.Path = strings.TrimSuffix(p.Path, "/")
	default:
		return "", errors.New("a command with a name runs in the project itself, so the project must be in the shared folder; " +
			"leave the name out, or give dir as a full path on that machine")
	}
	if p.Path == "" && p.Share != "" {
		p.Path = "."
	}
	if err := e.programs().Run(ctx, machine, name, p); err != nil {
		return "", err
	}
	e.readFrom(machine, name, 0)
	return e.readNamed(ctx, machine, name, 2*time.Second)
}

func programKey(machine, name string) string { return strings.ToLower(machine) + "/" + name }

func (e *Envs) readFrom(machine, name string, at int64) {
	e.foundMu.Lock()
	defer e.foundMu.Unlock()
	if e.readTo == nil {
		e.readTo = map[string]int64{}
	}
	e.readTo[programKey(machine, name)] = at
}

// maxNamedOutput is the most one read gives the agent.
const maxNamedOutput = 32 << 10

// readNamed is what a program said since this agent last read it.
func (e *Envs) readNamed(ctx context.Context, machine, name string, wait time.Duration) (string, error) {
	e.foundMu.Lock()
	from := e.readTo[programKey(machine, name)]
	e.foundMu.Unlock()
	o, err := e.programs().Output(ctx, machine, name, from, wait)
	if err != nil {
		return "", err
	}
	e.readFrom(machine, name, o.Next)
	text := o.Text
	if len(text) > maxNamedOutput {
		text, o.Cut = strings.ToValidUTF8(text[len(text)-maxNamedOutput:], ""), true
	}
	if o.Cut {
		text = "[…older output left out]\n" + text
	}
	head := fmt.Sprintf("[%s on %s: running for %s. It goes on without you; read more with env_output {\"env\": %q, \"job\": %q}]",
		name, machine, time.Since(o.Started).Round(time.Second), machine, name)
	if !o.Ended.IsZero() {
		head = fmt.Sprintf("[%s on %s: ended, exit %d]", name, machine, o.Exit)
	}
	return head + "\n" + text, nil
}

// namedOutput is env_output for a program with a name.
func (e *Envs) namedOutput(ctx context.Context, machine, name, send string, stop bool, wait time.Duration) (string, error) {
	if stop {
		if err := e.programs().Stop(ctx, machine, name); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s stopped on %s", name, machine), nil
	}
	if send != "" {
		if !strings.HasSuffix(send, "\n") {
			send += "\n"
		}
		if err := e.programs().Send(ctx, machine, name, send); err != nil {
			return "", err
		}
	}
	return e.readNamed(ctx, machine, name, wait)
}

// namedPrograms is one line per program with a name, on every machine.
func (e *Envs) namedPrograms(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c := e.programs()
	machines, _ := c.Machines(ctx) // without Tailscale: this machine only
	var b strings.Builder
	for _, m := range machines {
		list, err := c.ProgramsOf(ctx, m)
		if err != nil {
			continue
		}
		for _, p := range list {
			state := "running"
			if !p.Ended.IsZero() {
				state = fmt.Sprintf("ended, exit %d", p.Exit)
			}
			fmt.Fprintf(&b, "  job %s on %s (%s): %s\n", p.Name, m.Name, state, clip(p.Command, 120))
		}
	}
	return b.String()
}
