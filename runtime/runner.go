package axon

import (
	"os/exec"

	"github.com/atakang7/axon/v2/runtime/internal/writecheck"
)

// CommandRunner is the place an agent's tools work in, supplied by the host.
// The runtime hands it every program the model sets in motion and asks it
// about every path a file tool touches. What kind of place it is, the runtime
// does not know.
type CommandRunner interface {
	// Enclose changes cmd, which has not started, to run in this place. On an
	// error cmd must not run.
	Enclose(cmd *exec.Cmd) error
	// Shell is the program that runs a shell command here, or nil for the
	// machine's usual shell.
	Shell(command string) *exec.Cmd
	// Scratch is a folder outside the project that programs here may write in.
	Scratch() string
	// AllowPath reports why a file tool may not read, or write, path.
	AllowPath(path string, write bool) error
}

func runnerOf(ws Workspace) CommandRunner {
	if rp, ok := ws.(interface{ Runner() CommandRunner }); ok {
		return rp.Runner()
	}
	return nil
}

func allowPath(ws Workspace, abs string, write bool) error {
	if r := runnerOf(ws); r != nil {
		return r.AllowPath(abs, write)
	}
	return nil
}

// enclose is the last step before a program the model set in motion starts.
func enclose(r CommandRunner, cmd *exec.Cmd) error {
	if r == nil {
		return nil
	}
	return r.Enclose(cmd)
}

// scratchDir is where a tool keeps a temporary file its programs must reach;
// "" is the system's own.
func scratchDir(r CommandRunner) string {
	if r == nil {
		return ""
	}
	return r.Scratch()
}

func shellCommand(r CommandRunner, command string, background bool) *exec.Cmd {
	if r != nil {
		if cmd := r.Shell(command); cmd != nil {
			return cmd
		}
	}
	if background {
		return backgroundShellCommand(command)
	}
	return foregroundShellCommand(command)
}

// checker runs the checks that follow a write in the same place as the tools.
func checker(ws Workspace) writecheck.Checker {
	r := runnerOf(ws)
	if r == nil {
		return writecheck.Checker{}
	}
	return writecheck.Checker{Enclose: r.Enclose, Temp: r.Scratch()}
}
