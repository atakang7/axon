package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/coding/ui"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice"
)

// workerIdle is how long a worker waits for its next request before it ends.
const workerIdle = 30 * time.Minute

// onceContext is the context a one-shot run stops on; a variable so a test
// can stand in for Ctrl-C.
var onceContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// runOnce drives a single turn with no TUI. Ctrl-C ends the process here,
// which is the ordinary expectation for a one-shot command.
func runOnce(l launch, prompt string) (runErr error) {
	start := time.Now()
	ctx, stop := onceContext()
	defer stop()

	renderer := ui.NewPlain(os.Stdout, os.Stderr)
	defer renderer.Close()

	l.fresh = true
	agent, err := newAgent(l, fanOut(renderer.Emit, l.trace.Emit), maxIterationsOnce)
	if err != nil {
		return err
	}
	stopLive, err := goLive(l.settings, agent.SessionPath())
	// A one-shot run has no one to tell "close it": it waits for the holder to
	// finish or go stale, saying so once, instead of exiting with nothing done.
	for waited := false; errors.Is(err, ErrSessionInUse) && ctx.Err() == nil; waited = true {
		if !waited {
			fmt.Fprintf(os.Stderr, "axon: %v; waiting for it\n", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		stopLive, err = goLive(l.settings, agent.SessionPath())
	}
	if err != nil {
		agent.Close()
		return err
	}
	defer func() { closeRun(l, agent, stopLive, start, runErr) }()

	agent.StartFresh()
	if _, err := agent.Step(ctx, prompt); err != nil {
		if errors.Is(err, axon.ErrInterrupted) || errors.Is(err, context.Canceled) {
			return nil
		}

		return err
	}

	return nil
}

// runWorker runs a headless agent that executes initialPrompt (if any) and
// stays connected to the voice inbox so `axon voice` can send follow-ups,
// interrupt turns, and receive spoken answers back.
func runWorker(l launch, initialPrompt string, freshSession bool) (runErr error) {
	start := time.Now()
	ctx, stop := onceContext()
	defer stop()

	l.fresh = freshSession
	agent, err := newAgent(l, l.trace.Emit, maxIterationsOnce)
	if err != nil {
		return err
	}
	if freshSession {
		agent.Reset()
	}
	stopLive, _ := goLive(l.settings, agent.SessionPath())
	defer func() { closeRun(l, agent, stopLive, start, runErr) }()

	var busy atomic.Bool
	fromVoice := make(chan voice.Request, 4)
	go voice.WatchInbox(ctx, presenceOf(agent, busy.Load), fromVoice)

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
			answerVoice(replyPath, res, stepErr)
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
