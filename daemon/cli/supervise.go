package cli

// env_supervise.go: `axon env` is two processes. The one the login entry (or
// the container) starts is a supervisor; it runs the daemon as its child and
// starts a new one a second after it dies, however it died: killed, crashed,
// or exited to take a release. Windows has no restart-on-exit a user can
// register, so the daemon brings its own.
//
//	axon env (supervisor) ─ spawns ─▶ axon env (child, AXON_ENV_CHILD=1) serves :19336
//	         ◀── exits ─────────────┘  respawn after 1s

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/trust"
)

const (
	ChildEnv        = "AXON_ENV_CHILD"
	envRespawnAfter = time.Second
)

func superviseEnv() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("axon env: cannot find this axon binary: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// Only a daemon holding this machine's own key counts as ours.
	keys, err := trust.Open("", client.MachineName())
	if err != nil {
		return err
	}
	road, status := keys.Client(500*time.Millisecond), trust.URL(client.LocalAddr())+"/status"
	for ctx.Err() == nil {
		// A daemon left over from an earlier supervisor still serves: leave
		// it be, and take over once it dies.
		if !envAnswers(road, status) {
			child := exec.CommandContext(ctx, exe, os.Args[1:]...)
			child.Env = append(os.Environ(), ChildEnv+"=1")
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
			if err := child.Run(); err != nil && ctx.Err() == nil {
				log.Printf("axon env: daemon stopped (%v); restarting", err)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(envRespawnAfter):
		}
	}
	return nil
}

func envAnswers(road *http.Client, url string) bool {
	resp, err := road.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
