//go:build !windows

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"

	axon "github.com/atakang7/axon/v2/runtime"
)

type osRoom struct{}

func (r *Room) openOS() error  { return nil }
func (r *Room) closeOS() error { return nil }

// Run executes a command with a stripped environment (no model/API secrets)
// confined to the room's allowed working directory.
func (r *Room) Run(ctx context.Context, req axon.RunRequest) (axon.RunResult, error) {
	if err := r.AllowPath(req.Dir, false); err != nil {
		return axon.RunResult{}, err
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if req.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, "sh", "-c", req.Command)
	cmd.Dir = req.Dir
	cmd.Env = cleanEnv()
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
			err = nil
		}
	}
	return axon.RunResult{Output: buf.String(), ExitCode: code}, err
}

func cleanEnv() []string {
	keep := map[string]bool{"PATH": true, "TERM": true, "LANG": true, "LC_ALL": true, "TMPDIR": true}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if keep[k] {
			out = append(out, kv)
		}
	}
	return out
}
