// Command axon is a terminal coding agent built on the axon runtime.
//
// This file dispatches: a subcommand from the table below, or the agent in
// the mode its flags pick. Each mode has its own file (interactive.go,
// headless.go, editor_bridge.go, acp.go); launch.go turns flags, config and
// saved choices into what all of them start from.
package main

import (
	"fmt"
	"os"

	envcli "github.com/atakang7/axon/v2/env/cli"
	"github.com/atakang7/axon/v2/internal/proglog"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "axon: %v\n", err)
		exit(1)
	}
}

// exit is os.Exit; a variable so a test can run main without ending.
var exit = os.Exit

// Build metadata, injected at link time.
//
// DEPLOYMENT COUPLING: the names of these three variables are written into
// the ldflags in scripts/ship.sh and .github/workflows/release.yml. Renaming
// one here does not break the build — the linker ignores a -X for a symbol
// that does not exist — it just silently stops being set. Change them together.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

const commandList = `axon            start in this folder
axon <command>  context, costmap, env, help, log, memory, sessions-put,
                sink-put, stats, timemap, update, version, voice,
                who, world`

// commands are the words axon answers to besides starting an agent.
var commands = map[string]func(args []string) error{
	"context":      contextCmd,
	"costmap":      costmapCmd,
	"env":          envCmd,
	"log":          logCmd,
	"memory":       memoryCmd,
	"sink-put":     runSinkPut,
	"sessions-put": runSessionsPut,
	"stats":        statsCmd,
	"timemap":      timemapCmd,
	"update":       updateCmd,
	"voice":        voice.Run,
	"who":          whoCmd,
	"world":        worldCmd,
}

func run() error {
	cleanupOldBinary()
	if len(os.Args) > 1 {
		if cmd, ok := commands[os.Args[1]]; ok {
			return cmd(os.Args[2:])
		}
	}
	startAutoUpdate()

	opts, err := parseOptions()
	if err != nil {
		return err
	}
	switch {
	case opts.help:
		printHelp()
		return nil
	case opts.version:
		fmt.Printf("axon %s (%s, built %s)\n", version, commit, date)
		return nil
	}

	l, err := prepare(opts)
	if err != nil {
		return err
	}

	switch {
	case opts.stdio:
		return runEditorBridge(l)
	case opts.acp:
		return runACP(l)
	case opts.worker:
		return runWorker(l, opts.prompt, opts.newSession)
	case opts.prompt != "":
		return runOnce(l, opts.prompt)
	default:
		return runInteractive(l)
	}
}

func envCmd(args []string) error {
	return envcli.Run(args, envcli.Hooks{
		Version:         version,
		StartAutoUpdate: startAutoUpdate,
		CheckUpdate:     checkDaemonUpdate,
		WorkerFactory:   newControlWorkerFactory,
	})
}

// logCmd shows why the daemon or Voice was unwell.
func logCmd([]string) error { return proglog.Show(os.Stdout) }

func whoCmd([]string) error {
	settings, err := axon.Load()
	if err != nil {
		return err
	}
	return runWho(settings)
}
