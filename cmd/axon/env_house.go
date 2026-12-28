package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"github.com/atakang7/axon/v2/env"
	"github.com/atakang7/axon/v2/internal/config"
)

// The new daemon (package env) runs beside the old one until it can do all
// of its work. See docs/golden/README.md.

func newHouse(name string) *env.Daemon {
	return &env.Daemon{Name: name, Dir: envStateDir(), Net: &env.Tailnet{}, Log: sayHouse}
}

func sayHouse(line string) { fmt.Fprintln(os.Stderr, "axon env: "+line) }

// serveHouse runs the new daemon. Its failure must not stop the old one.
func serveHouse(ctx context.Context, d *env.Daemon) {
	if err := d.Serve(ctx); err != nil {
		sayHouse("the shared folder is off: " + err.Error())
	}
}

// shareEnv is `axon env share FOLDER`: this machine keeps the projects.
func shareEnv(args []string) error {
	if len(args) != 1 || args[0] == "" || args[0][0] == '-' {
		return errors.New("usage: axon env share FOLDER   (the folder your projects are in)")
	}
	if config.UserDir() == "" {
		return errors.New("axon env share: no home folder to keep settings in")
	}
	if os.Getenv("SUDO_USER") != "" {
		return errors.New("axon env share: run it without sudo; it asks for the password when it needs it")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Println("Sharing this folder with your own devices. This sets up Samba and may ask for your password.")
	if err := env.Offer(ctx, envStateDir(), args[0]); err != nil {
		return fmt.Errorf("axon env share: %w", err)
	}
	fmt.Println("Done. Your other machines open it by themselves while `axon env` runs on them and here.")
	return nil
}
