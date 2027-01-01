package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/atakang7/axon/v2/internal/fresh"
	"github.com/atakang7/axon/v2/mobile"
)

func mobileCmd(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The phone asks again by itself, so Mobile is always free to restart.
	fresh.OnReplaced(func() bool { stop(); return true })
	return mobile.Run(ctx, args)
}
