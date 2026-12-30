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
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"time"

	axon "github.com/atakang7/axon/v2/runtime"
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
	status := "http://" + axon.LocalEnvAddr() + "/status"
	for ctx.Err() == nil {
		// A daemon left over from an earlier supervisor still serves: leave
		// it be, and take over once it dies.
		if !envAnswers(status) {
			child := exec.CommandContext(ctx, exe, os.Args[1:]...)
			child.Env = append(os.Environ(), ChildEnv+"=1")
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
			if err := child.Run(); err != nil && ctx.Err() == nil {
				fmt.Fprintf(os.Stderr, "axon env: daemon stopped (%v); restarting\n", err)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(envRespawnAfter):
		}
	}
	return nil
}

// Answers reports whether an axon env daemon responds HTTP 200 at url.
func Answers(url string) bool { return envAnswers(url) }

func envAnswers(url string) bool {
	resp, err := (&http.Client{Timeout: 500 * time.Millisecond}).Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
