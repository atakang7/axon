package main

// env_watchdog.go: bring this machine's daemon back when it dies. Login
// entries only start it once; a killed daemon stays dead until the next
// login. Every running axon checks it, and restarts it from the registered
// command when it stops answering. A second axon racing to restart finds the
// port taken and its copy exits.

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/atakang7/axon/v2"
)

const envWatchEvery = 5 * time.Second

func envWatchdog(ctx context.Context) {
	url := fmt.Sprintf("http://127.0.0.1:%d/status", axon.EnvPort)
	client := &http.Client{Timeout: time.Second}
	for {
		if !envAnswers(client, url) {
			if cmd, ok := autostartCommand(); ok {
				_ = startDetached(cmd)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(envWatchEvery):
		}
	}
}

func envAnswers(c *http.Client, url string) bool {
	resp, err := c.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

var quotedArg = regexp.MustCompile(`"([^"]*)"`)

// autostartCommand is the daemon command registered for login, when one is.
// Only Windows needs it: launchd (KeepAlive) and systemd (Restart=always)
// restart theirs.
func autostartCommand() ([]string, bool) {
	if runtime.GOOS != "windows" {
		return nil, false
	}
	out, err := exec.Command("reg", "query", runKey, "/v", runValue).Output()
	if err != nil {
		return nil, false
	}
	return parseRunLine(string(out))
}

func parseRunLine(out string) ([]string, bool) {
	i := strings.Index(out, "REG_SZ")
	if i < 0 {
		return nil, false
	}
	var cmd []string
	for _, m := range quotedArg.FindAllStringSubmatch(out[i:], -1) {
		cmd = append(cmd, m[1])
	}
	return cmd, len(cmd) > 1
}

// startDetached starts cmd so it outlives this process.
func startDetached(cmd []string) error {
	start := exec.Command(cmd[0], cmd[1:]...)
	detach(start)
	if err := start.Start(); err != nil {
		// the job this runs in may forbid breaking away; start it detached anyway
		start = exec.Command(cmd[0], cmd[1:]...)
		detachNoBreakaway(start)
		if err := start.Start(); err != nil {
			return err
		}
	}
	return start.Process.Release()
}
