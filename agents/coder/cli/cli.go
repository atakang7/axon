// Package cli is the program axon-coder: Coder, and the commands that look at
// what it did.
package cli

import (
	"errors"

	"github.com/atakang7/axon/agents/coder/host"
	"github.com/atakang7/axon/agents/coder/serve"
)

// commands are the words it answers to besides starting an agent.
var commands = map[string]func(args []string) error{
	"context":      contextCmd,
	"costmap":      costmapCmd,
	"memory":       memoryCmd,
	"sessions-put": host.RunSessionsPut,
	"sink-put":     host.RunSinkPut,
	"stats":        statsCmd,
	"timemap":      timemapCmd,
	"world":        worldCmd,
}

// Run does what args say: a command, or an agent that another program talks to.
func Run(args []string) error {
	if len(args) > 0 {
		if do, ok := commands[args[0]]; ok {
			return do(args[1:])
		}
	}
	opts, err := parseOptions(args)
	if err != nil {
		return err
	}
	if opts.help {
		printHelp()
		return nil
	}
	if !opts.stdio && !opts.worker && !opts.acp {
		return errors.New("axon-coder is an agent for another program to talk to: open it with axon, or give it -acp")
	}
	l, err := host.Prepare(opts.run)
	if err != nil {
		return err
	}
	switch {
	case opts.stdio:
		return serve.RunOld(l)
	case opts.worker:
		return host.RunWorker(l, opts.prompt, opts.newSession)
	case opts.acp && opts.watched:
		return serve.Run(l, 0)
	}
	return serve.Run(l, host.MaxIterationsOnce)
}

// Launch is the agent args ask for, ready to start.
func Launch(args []string) (host.Launch, error) {
	opts, err := parseOptions(args)
	if err != nil {
		return host.Launch{}, err
	}
	return host.Prepare(opts.run)
}
