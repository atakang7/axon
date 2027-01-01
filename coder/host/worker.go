package host

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// workerIdle is how long a worker waits for its next request before it ends.
const workerIdle = 30 * time.Minute

// OnceContext is the context a one-shot run stops on; a variable so a test
// can stand in for Ctrl-C.
var OnceContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// RunWorker runs a headless agent that executes initialPrompt (if any) and
// stays connected to the voice inbox so `axon voice` can send follow-ups,
// interrupt turns, and receive spoken answers back.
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

	var busy atomic.Bool
	fromVoice := make(chan VoiceRequest, 4)
	go WatchVoice(ctx, PresenceOf(agent, busy.Load), fromVoice)

	// Requests come from this loop only. A new one stops the one before it and
	// waits until that has really ended: an agent takes one turn at a time.
	stopStep, stepDone := func() {}, make(chan struct{})
	close(stepDone)
	startStep := func(text, replyPath string) {
		if busy.Load() {
			stopStep()
			agent.Interrupt()
		}
		select {
		case <-stepDone:
		case <-ctx.Done():
			return
		}
		sctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		stopStep, stepDone = cancel, done
		busy.Store(true)
		go func() {
			defer close(done)
			defer busy.Store(false)
			defer cancel()
			res, stepErr := agent.Step(sctx, text)
			AnswerVoice(replyPath, res, stepErr)
		}()
	}

	if strings.TrimSpace(initialPrompt) != "" {
		startStep(initialPrompt, "")
	}

	idle := time.NewTimer(workerIdle)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			agent.Interrupt()
			return nil
		case <-idle.C:
			if !busy.Load() {
				return nil
			}
			idle.Reset(workerIdle)
		case req := <-fromVoice:
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(workerIdle)
			startStep(req.Text, req.Reply)
		}
	}
}
