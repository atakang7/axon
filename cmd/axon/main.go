// Command axon is a terminal coding agent built on the axon runtime.
//
// This file dispatches: a subcommand from the table below, or the agent in
// the mode its flags pick. Each mode has its own file (interactive.go,
// headless.go, editor_bridge.go, acp.go); launch.go turns flags, config and
// saved choices into what all of them start from.
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"

	voiceagent "github.com/atakang7/axon/v2/agents/voice"
	"github.com/atakang7/axon/v2/coder/browser"
	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/serve"
	"github.com/atakang7/axon/v2/daemon"
	envcli "github.com/atakang7/axon/v2/daemon/cli"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/extension"
	"github.com/atakang7/axon/v2/internal/autostart"
	"github.com/atakang7/axon/v2/internal/fresh"
	"github.com/atakang7/axon/v2/internal/proglog"
	"github.com/atakang7/axon/v2/internal/records"
	"github.com/atakang7/axon/v2/pchelper"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/terminal"
	"github.com/atakang7/axon/v2/voice"
)

func main() {
	err := run()
	if next := fresh.Next(); err == nil && next != "" {
		err = startNext(next)
	}
	if err != nil {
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
axon <command>  allow, context, costmap, env, help, hub, key, log, memory, mobile,
                sessions-put, sink-put, stats, timemap, tools, update, version,
                voice, who, window, world`

// commands are the words axon answers to besides starting an agent.
var commands = map[string]func(args []string) error{
	"allow":        allowCmd,
	"context":      contextCmd,
	"costmap":      costmapCmd,
	"env":          envCmd,
	"hub":          hubCmd,
	"key":          keyCmd,
	"log":          logCmd,
	"memory":       memoryCmd,
	"mobile":       mobileCmd,
	"sink-put":     host.RunSinkPut,
	"sessions-put": host.RunSessionsPut,
	"stats":        statsCmd,
	"timemap":      timemapCmd,
	"tools":        func(args []string) error { return envcli.Tools(args, version) },
	"update":       updateCmd,
	"agent":        agentCmd,
	"voice":        voiceCmd,
	"window":       envcli.Bridge,
	"who":          whoCmd,
	"world":        worldCmd,
}

func init() {
	host.Version, terminal.Version = version, version
	fresh.Self = versionLine()
	browser.EmbeddedMentorBridge = extension.MentorBridge
}

func run() error {
	cleanupOldBinary()
	if exe, err := executable(); err == nil {
		go fresh.Watch(context.Background(), exe)
	}
	if len(os.Args) > 1 {
		if cmd, ok := commands[os.Args[1]]; ok {
			takeReleases()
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
		fmt.Println(versionLine())
		return nil
	}

	l, err := host.Prepare(opts.run)
	if err != nil {
		return err
	}

	switch {
	case opts.stdio:
		return serve.RunOld(l)
	case opts.acp:
		if opts.watched {
			return serve.Run(l, 0)
		}
		return serve.Run(l, host.MaxIterationsOnce)
	case opts.worker:
		return host.RunWorker(l, opts.prompt, opts.newSession)
	case opts.prompt != "":
		return once(l, opts.prompt)
	default:
		return openTerminal(os.Args[1:])
	}
}

// once does one prompt with an agent in this process, for a script.
func once(l host.Launch, prompt string) error {
	ctx, stop := host.OnceContext()
	defer stop()
	here, there := net.Pipe()
	agent := serve.New(context.Background(), l)
	go func() { _ = agent.Serve(there) }()
	cwd, _ := os.Getwd()
	err := terminal.Once(ctx, here, cwd, prompt)
	agent.Close()
	return err
}

// openTerminal opens Axon Terminal on an agent this machine's daemon runs.
func openTerminal(args []string) error {
	with := terminal.Launcher{
		Open: envcli.Window, Install: installUpdate, Replaced: fresh.OnReplaced, Env: envcli.Command,
		Offer: func(ctx context.Context) string {
			if o := envcli.FindOffer(ctx); len(o.Others) > 0 {
				return o.String()
			}
			return ""
		},
	}
	if os.Getenv("AXON_NO_AUTO_UPDATE") != "1" && version != "dev" {
		with.Watch = installReleases
	}
	return terminal.Run(args, with)
}

func versionLine() string { return fmt.Sprintf("axon %s (%s, built %s)", version, commit, date) }

func envCmd(args []string) error {
	var helper daemon.Helper
	if pchelper.HasDesktop() {
		helper = pchelper.New()
	}
	return envcli.Run(args, envcli.Hooks{
		Version:         version,
		StartAutoUpdate: startAutoUpdate,
		Redact:          axon.Redactor(),
		Desktop:         pchelper.HasDesktop(),
		Helper:          helper,
		StateStore:      stateStore,
	})
}

// stateStore is the database that remembers what every agent does, if any.
func stateStore() *state.ClickHouseStore {
	settings, err := axon.Load()
	if err != nil {
		return nil
	}
	if db, ok := records.FindClickHouse(settings.Records.NewSink()); ok {
		return &state.ClickHouseStore{DB: db}
	}
	return nil
}

// logCmd shows why the daemon or Voice was unwell.
func logCmd([]string) error { return proglog.Show(os.Stdout) }

func whoCmd([]string) error { return envcli.Who(stateStore) }

// agents are the ones axon can start besides Coder; each speaks ACP on its
// input and output.
var agents = map[string]func(args []string) error{"voice": voiceagent.Run}

func agentCmd(args []string) error {
	if len(args) > 0 {
		if run, ok := agents[args[0]]; ok {
			return run(args[1:])
		}
	}
	return fmt.Errorf("there is no agent %q", strings.Join(args, " "))
}

func voiceCmd(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	again := []string{exe, "voice", "-fg"}
	return voice.Run(args, voice.Launcher{
		Open: envcli.Window,
		AtLogin: func(on bool) (string, error) {
			if on {
				return autostart.InstallSpec(autostart.VoiceSpec, again, false)
			}
			return autostart.RemoveSpec(autostart.VoiceSpec)
		},
		Start:    func() error { return autostart.StartDetached(again) },
		Log:      func(run func() error) error { return proglog.Run("voice", axon.Redactor(), run) },
		Replaced: fresh.OnReplaced,
	})
}
