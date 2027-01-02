package terminal

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/acp/piece"
)

// Main is the program axon-terminal: the window, or with -prompt one prompt
// without it, for a script.
func Main(args []string) error {
	prompt, rest := takePrompt(args)
	if prompt != "" {
		return oneShot(rest, prompt)
	}
	return Run(rest, Launcher{
		Open: piece.Open, Install: install, Replaced: piece.OnReplaced, Env: env,
		Offer: func(ctx context.Context) string {
			offer, _ := piece.Ask(ctx, piece.Daemon, "env", "offer") // no answer, no offer
			return offer
		},
	})
}

// takePrompt parts the prompt from what is the agent's to read.
func takePrompt(args []string) (prompt string, rest []string) {
	for i, a := range args {
		name, value, joined := strings.Cut(strings.TrimPrefix(a, "-"), "=")
		switch {
		case name != "prompt" && name != "-prompt" || !strings.HasPrefix(a, "-"):
		case joined:
			return value, slices.Delete(slices.Clone(args), i, i+1)
		case i+1 < len(args):
			return args[i+1], slices.Delete(slices.Clone(args), i, i+2)
		}
	}
	return "", args
}

// StartAgent starts an agent for one prompt. wait ends it and says how it
// ended. A variable so a test can have one without a program.
var StartAgent = func(args []string) (line io.ReadWriteCloser, wait func() error, err error) {
	// It outlives Ctrl-C, so it can still be told to stop.
	cmd, err := piece.Command(context.Background(), piece.Coder, append([]string{"-acp"}, args...)...)
	if err != nil {
		return nil, nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return pipes{out, in}, func() error {
		_ = in.Close()
		defer time.AfterFunc(10*time.Second, func() { _ = cmd.Process.Kill() }).Stop()
		return cmd.Wait()
	}, nil
}

type pipes struct {
	io.Reader
	io.WriteCloser
}

func oneShot(args []string, prompt string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	line, wait, err := StartAgent(args)
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	err = Once(ctx, line, cwd, prompt)
	ended := wait()
	var code *exec.ExitError
	if err != nil && errors.As(ended, &code) {
		return ended // the agent has said why
	}
	return err
}

// install is /update.
func install() string { return said(piece.Ask(context.Background(), piece.Launcher, "update")) }

// env is /env: the machines, or this one's daemon at login.
func env(arg string) string {
	do := map[string]string{"": "list", "install": "install", "yes": "install", "no": "decline", "decline": "decline"}[strings.TrimSpace(arg)]
	if do == "" {
		return "/env " + arg + ": unknown; use /env, /env install or /env no"
	}
	return said(piece.Ask(context.Background(), piece.Daemon, "env", do))
}

func said(out string, err error) string {
	if err != nil {
		return err.Error()
	}
	return out
}
