//go:build !windows

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	axon "github.com/atakang7/axon/v2/runtime"
)

type osRoom struct {
	backend string // "bwrap" (linux) or "sandbox-exec" (darwin)
	bin     string
}

func (r *Room) openOS() error {
	if r.cfg.Outside {
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		bin, err := exec.LookPath("sandbox-exec")
		if err != nil {
			return fmt.Errorf("sandbox: macOS sandbox-exec not found (refusing unsandboxed execution): %w", err)
		}
		r.os.backend = "sandbox-exec"
		r.os.bin = bin
		return nil
	default:
		bin, err := exec.LookPath("bwrap")
		if err != nil {
			return fmt.Errorf("sandbox: bubblewrap (bwrap) not found (refusing unsandboxed execution): %w", err)
		}
		r.os.backend = "bwrap"
		r.os.bin = bin
		return nil
	}
}

func (r *Room) closeOS() error { return nil }

// Run executes a command inside the OS-enforced sandbox with a stripped
// environment (no model/API secrets), confined to the room's allowed folders
// and with network namespaces/rules enforcing internet: off.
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

	var cmd *exec.Cmd
	switch {
	case r.cfg.Outside:
		cmd = exec.CommandContext(runCtx, "sh", "-c", req.Command)
		cmd.Dir = req.Dir
	case r.os.backend == "bwrap":
		args := r.bwrapArgs(req.Dir, req.Command)
		cmd = exec.CommandContext(runCtx, r.os.bin, args...)
	case r.os.backend == "sandbox-exec":
		profile := r.seatbeltProfile()
		cmd = exec.CommandContext(runCtx, r.os.bin, "-p", profile, "sh", "-c", req.Command)
		cmd.Dir = req.Dir
	default:
		return axon.RunResult{}, errors.New("sandbox: OS room is not open")
	}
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

func (r *Room) bwrapArgs(dir, command string) []string {
	args := []string{
		"--unshare-all",
		"--die-with-parent",
		"--new-session",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
	}
	if r.cfg.Internet {
		args = append(args, "--share-net")
	}
	for _, sysDir := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc"} {
		if _, err := os.Stat(sysDir); err == nil {
			args = append(args, "--ro-bind", sysDir, sysDir)
		}
	}
	for _, g := range r.folders {
		if g.Write {
			args = append(args, "--bind", g.Path, g.Path)
		} else {
			args = append(args, "--ro-bind", g.Path, g.Path)
		}
	}
	args = append(args, "--chdir", dir, "--", "sh", "-c", command)
	return args
}

func (r *Room) seatbeltProfile() string {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	b.WriteString("(allow process*)\n(allow sysctl-read)\n(allow mach-lookup)\n")
	b.WriteString("(allow file-read-metadata)\n")
	for _, sysDir := range []string{"/usr", "/bin", "/sbin", "/System", "/Library", "/private/var/db", "/dev", "/private/tmp"} {
		fmt.Fprintf(&b, "(allow file-read* (subpath %q))\n", sysDir)
	}
	for _, g := range r.folders {
		fmt.Fprintf(&b, "(allow file-read* (subpath %q))\n", g.Path)
		if g.Write {
			fmt.Fprintf(&b, "(allow file-write* (subpath %q))\n", g.Path)
		}
	}
	if r.cfg.Internet {
		b.WriteString("(allow network*)\n")
	}
	return b.String()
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
