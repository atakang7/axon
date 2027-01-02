package terminal

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/atakang7/axon/v2/acp/view"
	"github.com/atakang7/axon/v2/terminal/ui"
)

// Once has the agent behind rw do one prompt in cwd, in a new session, without
// a screen: the answer goes to stdout and everything else to stderr. When ctx
// ends the agent is stopped.
func Once(ctx context.Context, rw io.ReadWriteCloser, cwd, prompt string) error {
	renderer := ui.NewPlain(os.Stdout, os.Stderr)
	defer renderer.Close()
	// The line outlives ctx, so the agent can still be told to stop.
	agent := &remote{ctx: context.WithoutCancel(ctx), cwd: cwd, emit: renderer.Emit,
		dial: func(context.Context) (io.ReadWriteCloser, error) { return rw, nil }}
	if err := openRemote(agent, "", true); err != nil {
		return err
	}
	defer agent.hangup()
	defer context.AfterFunc(ctx, agent.Interrupt)()
	if ctx.Err() != nil {
		return nil
	}
	if err := agent.Step(agent.ctx, prompt); err != nil && !errors.Is(err, view.ErrInterrupted) {
		return err
	}
	return nil
}
