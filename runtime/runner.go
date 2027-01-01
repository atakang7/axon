package axon

import (
	"context"
	"time"
)

// RunRequest is one shell command the runtime asks its host to run.
type RunRequest struct {
	Command string
	Dir     string
	Timeout time.Duration
}

// RunResult is the captured output and exit status of a RunRequest.
type RunResult struct {
	Output   string
	ExitCode int
}

// CommandRunner is the socket the runtime calls to run shell commands and
// validate file paths. The runtime knows only "run this" and never what kind
// of room (or sandbox) sits behind it.
type CommandRunner interface {
	Run(ctx context.Context, req RunRequest) (RunResult, error)
	AllowPath(path string, write bool) error
	InternetAllowed() bool
}

type runnerProvider interface {
	Runner() CommandRunner
}

func runnerOf(ws Workspace) CommandRunner {
	if rp, ok := ws.(runnerProvider); ok {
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
