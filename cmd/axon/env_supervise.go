package main

// env_supervise.go: `axon env` is two processes. The one the login entry (or
// the container) starts is a supervisor; it runs the daemon as its child and
// starts a new one a second after it dies, however it died: killed, crashed,
// or exited to take a release. Windows has no restart-on-exit a user can
// register, so the daemon brings its own. A new release that keeps crashing is
// taken back to the axon before it.
//
//	axon env (supervisor) ─ spawns ─▶ axon env (child, AXON_ENV_CHILD=1) serves :19336
//	         ◀── exits ─────────────┘  respawn after 1s

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"time"

	"github.com/atakang7/axon/v2/internal/daemon"
	"github.com/atakang7/axon/v2/internal/update"
)

const (
	envChildEnv     = "AXON_ENV_CHILD"
	envRespawnAfter = time.Second
	// A new release has proved itself once its daemon ran this long, and
	// goes when it crashed before that so many times in a row.
	envProvenAfter = time.Minute
	envTries       = 5
)

func superviseEnv() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("axon env: cannot find this axon binary: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	status := "http://" + daemon.LocalAddr() + "/status"
	crashes := 0
	for ctx.Err() == nil {
		// A daemon left over from an earlier supervisor still serves: leave
		// it be, and take over once it dies.
		if !envAnswers(status) {
			update.Mend(exe)
			trial, began := update.Begin(exe), time.Now()
			child := exec.CommandContext(ctx, exe, os.Args[1:]...)
			child.Env = append(os.Environ(), envChildEnv+"=1")
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
			err := child.Run()
			if err != nil && ctx.Err() == nil {
				fmt.Fprintf(os.Stderr, "axon env: daemon stopped (%v); restarting\n", err)
			}
			if err == nil || !trial.New() || time.Since(began) >= envProvenAfter {
				crashes = 0
			} else if crashes++; crashes == envTries {
				crashes = 0
				bad, err := update.Back(ctx, exe, defaultUpdateStatePath())
				if err != nil {
					fmt.Fprintf(os.Stderr, "axon env: the new release keeps stopping, and going back failed: %v\n", err)
				} else {
					fmt.Fprintf(os.Stderr, "axon env: %s keeps stopping here; back in the axon before it\n", bad)
				}
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(envRespawnAfter):
		}
	}
	return nil
}

func envAnswers(url string) bool {
	resp, err := (&http.Client{Timeout: 500 * time.Millisecond}).Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
