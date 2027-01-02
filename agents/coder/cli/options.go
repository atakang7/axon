package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/atakang7/axon/agents/coder/host"
)

// commandLine is what the person typed after axon.
type commandLine struct {
	run        host.Options
	prompt     string
	worker     bool
	newSession bool
	stdio      bool
	acp        bool
	watched    bool
	help       bool
}

// parseOptions reads the command line and refuses combinations that make no
// sense.
func parseOptions(args []string) (commandLine, error) {
	var o commandLine
	limit := -1
	flag := flags(&o, &limit)
	if err := flag.Parse(args); err != nil {
		return o, err
	}
	switch word := flag.Arg(0); {
	case word == "help" && flag.NArg() == 1:
		o.help = true
	case word != "":
		// Dropping it silently would start something the user did not ask for.
		return o, fmt.Errorf("unknown command %q; to run one prompt: axon -prompt \"...\"", word)
	}
	if o.help {
		return o, nil
	}
	if o.stdio && (o.acp || o.prompt != "") {
		return o, errors.New("--stdio cannot be used with --acp or --prompt")
	}
	if o.acp && o.prompt != "" {
		return o, errors.New("--acp and --prompt cannot be used together")
	}
	if limit < -1 {
		return o, fmt.Errorf("-context-limit %d is not a size: use 0 for no limit, or a token count", limit)
	}
	if limit >= 0 {
		o.run.ContextLimit = &limit
	}
	return o, nil
}

// flags are what you can say after axon.
func flags(o *commandLine, limit *int) *flag.FlagSet {
	flag := flag.NewFlagSet("axon", flag.ContinueOnError)
	flag.StringVar(&o.run.Agent, "agent", "", "path to an axon.yaml agent manifest")
	flag.StringVar(&o.run.Config, "config", "", "path to an agent manifest or legacy config file")
	flag.StringVar(&o.prompt, "prompt", "", "run one prompt non-interactively and exit")
	flag.BoolVar(&o.worker, "worker", false, "run as a headless voice-managed worker (stays listening to voice inbox)")
	flag.StringVar(&o.run.Session, "session", "", "keep this agent's session in a place of its own under this name, and resume it there")
	flag.BoolVar(&o.newSession, "new", false, "start a brand-new session instead of resuming the folder's latest session")
	flag.BoolVar(&o.run.NoReasoning, "no-reasoning", false, "disable model reasoning tokens at the API level")
	flag.BoolVar(&o.stdio, "stdio", false, "the messages before ACP, for windows that do not speak it yet")
	flag.BoolVar(&o.acp, "acp", false, "run as an ACP v1 agent over stdio")
	flag.BoolVar(&o.watched, "watched", false, "with -acp: a person is watching, so a prompt may take as many steps as it needs")
	flag.IntVar(limit, "context-limit", -1, "input-token ceiling for one request; 0 means no limit (-1 leaves it to the config)")
	flag.StringVar(&o.run.Mode, "mode", "", "how the agent works: default, or agile (short structured thinking, fast actions); also AXON_MODE or \"mode\" in models.json")
	return flag
}

func printHelp() {
	var o commandLine
	var limit int
	all := flags(&o, &limit)
	all.SetOutput(os.Stdout)
	all.PrintDefaults()
}
