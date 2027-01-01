package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/atakang7/axon/v2/coder/host"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/terminal/ui"
)

// Once drives a single turn with no TUI. Ctrl-C ends the process here,
// which is the ordinary expectation for a one-shot command.
func Once(l host.Launch, prompt string) (runErr error) {
	start := time.Now()
	ctx, stop := host.OnceContext()
	defer stop()

	renderer := ui.NewPlain(os.Stdout, os.Stderr)
	defer renderer.Close()

	l.Fresh = true
	agent, err := host.NewAgent(l, renderer.Emit, host.MaxIterationsOnce)
	if err != nil {
		return err
	}
	stopLive, err := host.GoLive(l.Settings, agent.SessionPath())
	// A one-shot run has no one to tell "close it": it waits for the holder to
	// finish or go stale, saying so once, instead of exiting with nothing done.
	for waited := false; errors.Is(err, host.ErrSessionInUse) && ctx.Err() == nil; waited = true {
		if !waited {
			fmt.Fprintf(os.Stderr, "axon: %v; waiting for it\n", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		stopLive, err = host.GoLive(l.Settings, agent.SessionPath())
	}
	if err != nil {
		agent.Close()
		return err
	}
	defer func() { host.CloseRun(l, agent, stopLive, start, runErr) }()

	agent.StartFresh()
	if _, err := agent.Step(ctx, prompt); err != nil {
		if errors.Is(err, axon.ErrInterrupted) || errors.Is(err, context.Canceled) {
			return nil
		}

		return err
	}

	return nil
}
