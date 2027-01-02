package host

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// OnceContext is the context a one-shot run stops on; a variable so a test
// can stand in for Ctrl-C.
var OnceContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// RunWorker runs a headless agent that executes initialPrompt (if any).
func RunWorker(l Launch, initialPrompt string, freshSession bool) (runErr error) {
	start := time.Now()
	ctx, stop := OnceContext()
	defer stop()

	l.Fresh = freshSession
	agent, err := NewAgent(l, nil, MaxIterationsOnce)
	if err != nil {
		return err
	}
	if freshSession {
		agent.Reset()
	}
	stopLive, _ := GoLive(l.Settings, agent.SessionPath())
	defer func() { CloseRun(l, agent, stopLive, start, runErr) }()

	if strings.TrimSpace(initialPrompt) != "" {
		_, runErr = agent.Step(ctx, initialPrompt)
	}
	return runErr
}
