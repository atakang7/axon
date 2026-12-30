package ui

import (
	"fmt"
	"sort"
	"strings"

	axon "github.com/atakang7/axon/v2/runtime"
)

// command.go owns the slash commands: input that axon handles itself
// instead of sending to the model.
//
// A handler never touches the terminal and never mutates the UI. It acts on
// the agent, then describes what happened in a result the model applies. That
// split is what keeps "what a command does" readable in one table, separate
// from "how the screen changes".

// commandResult is what a handler reports back. The zero value means the
// command did nothing worth saying.
type commandResult struct {
	// Notice is shown to the user as runtime chatter.
	Notice string

	// Err marks the command as failed; Notice is ignored when it is set.
	Err error

	// Quit ends the program.
	Quit bool

	// Reset tells the UI to clear its own transcript state, because the
	// session behind it was wiped.
	Reset bool

	// SelectModel tells the UI to open the model selection list.
	SelectModel bool

	// SelectPruner tells the UI to open the checkpoint model selection list.
	SelectPruner bool

	// SelectExplorer tells the UI to open the explorer model selection list.
	SelectExplorer bool

	// Update tells the UI to install the latest release in the background.
	Update bool

	// Env is /env's argument: "" lists the environment daemons, "install"
	// starts one on this machine, "no" declines the offer. EnvSet marks it given.
	Env    string
	EnvSet bool

	// SelectSession tells the UI to open the session switcher list.
	SelectSession bool

	// ModelQuery optionally filters /model (e.g. "free" or a search term).
	ModelQuery string

	// Action + ActionArg dispatch rich UI controls handled by Model (route,
	// think, web, brother, browser, limit, compact, context, plan, status,
	// theme, fav, and OpenRouter inference options).
	Action    string
	ActionArg string
}

// command is one slash command.
type command struct {
	// Name is typed with a leading slash, e.g. "/undo".
	Name string

	// Arg names the argument in help output, empty when there is none.
	Arg string

	// Help is the one-line description.
	Help string

	// Run performs the command. It receives the argument with surrounding
	// space already trimmed.
	Run func(agent *axon.Agent, arg string) commandResult
}

// commands is the whole set, keyed by name. Adding a command means adding one
// entry here and nothing else.
var commands = map[string]command{
	"/new": {
		Name: "/new",
		Help: "wipe the session and start over",
		Run: func(agent *axon.Agent, _ string) commandResult {
			agent.Reset()

			return commandResult{Notice: "session cleared", Reset: true}
		},
	},

	"/undo": {
		Name: "/undo",
		Help: "revert the last file edit, byte for byte",
		Run: func(agent *axon.Agent, _ string) commandResult {
			path, ok := agent.Undo()
			if !ok {
				return commandResult{Notice: "nothing to undo"}
			}

			return commandResult{Notice: "reverted " + path}
		},
	},

	"/cd": {
		Name: "/cd",
		Arg:  "<path>",
		Help: "change the working directory",
		Run: func(agent *axon.Agent, arg string) commandResult {
			if arg == "" {
				return commandResult{Err: fmt.Errorf("/cd needs a path")}
			}

			cwd, err := agent.Cd(arg)
			if err != nil {
				return commandResult{Err: err}
			}

			return commandResult{Notice: "cwd " + cwd}
		},
	},

	"/pwd": {
		Name: "/pwd",
		Help: "show the working directory",
		Run: func(agent *axon.Agent, _ string) commandResult {
			if agent == nil || agent.Session() == nil {
				return commandResult{Err: fmt.Errorf("no active session")}
			}
			return commandResult{Notice: agent.Session().Cwd}
		},
	},

	"/session": {
		Name: "/session",
		Help: "show session file, turn count and pending undos",
		Run: func(agent *axon.Agent, _ string) commandResult {
			if agent == nil || agent.Session() == nil {
				return commandResult{Err: fmt.Errorf("no active session")}
			}
			session := agent.Session()

			return commandResult{Notice: fmt.Sprintf("turn %d · %d messages · %d %s · %s",
				session.Turn,
				len(session.Messages),
				len(session.Edits), plural(len(session.Edits), "edit", "edits"),
				agent.SessionPath(),
			)}
		},
	},

	"/model": {
		Name: "/model",
		Arg:  "[query|free]",
		Help: "select a model (configured + OpenRouter catalog; 'free' for free only)",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{SelectModel: true, ModelQuery: arg}
		},
	},

	"/fav": {
		Name: "/fav",
		Arg:  "[model]",
		Help: "star or unstar a favorite model (default: current model)",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "fav", ActionArg: arg}
		},
	},

	"/route": {
		Name: "/route",
		Arg:  "[provider|auto]",
		Help: "choose the OpenRouter provider route for the current model",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "route", ActionArg: arg}
		},
	},

	"/think": {
		Name: "/think",
		Arg:  "[level]",
		Help: "set reasoning effort (default, none, minimal, low, medium, high, xhigh, max)",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "think", ActionArg: arg}
		},
	},

	"/web": {
		Name: "/web",
		Arg:  "[on|off]",
		Help: "toggle OpenRouter web search plugin",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "web", ActionArg: arg}
		},
	},

	"/hide-thinking": {
		Name: "/hide-thinking",
		Arg:  "[on|off]",
		Help: "toggle excluding reasoning tokens from responses",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "hide-thinking", ActionArg: arg}
		},
	},

	"/verbosity": {
		Name: "/verbosity",
		Arg:  "[default|low|medium|high|max]",
		Help: "set OpenRouter response verbosity",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "verbosity", ActionArg: arg}
		},
	},

	"/temp": {
		Name: "/temp",
		Arg:  "[0.0-2.0|default]",
		Help: "set sampling temperature or reset to default",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "temp", ActionArg: arg}
		},
	},

	"/sort": {
		Name: "/sort",
		Arg:  "[default|price|throughput|latency]",
		Help: "set OpenRouter provider routing sort",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "sort", ActionArg: arg}
		},
	},

	"/zdr": {
		Name: "/zdr",
		Arg:  "[on|off]",
		Help: "toggle OpenRouter Zero Data Retention routing",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "zdr", ActionArg: arg}
		},
	},

	"/middleout": {
		Name: "/middleout",
		Arg:  "[on|off]",
		Help: "toggle OpenRouter middle-out prompt compression",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "middleout", ActionArg: arg}
		},
	},

	"/brother": {
		Name: "/brother",
		Arg:  "[off|chatgpt|claude|gemini|strict]",
		Help: "select Brother / Mentor LLM or toggle Strict Council",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "brother", ActionArg: arg}
		},
	},

	"/browser": {
		Name: "/browser",
		Arg:  "[on|off]",
		Help: "toggle Chrome DevTools MCP browser tools",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "browser", ActionArg: arg}
		},
	},

	"/limit": {
		Name: "/limit",
		Arg:  "[tokens|unlimited]",
		Help: "set context token ceiling (e.g. 128k, 200k, unlimited)",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "limit", ActionArg: arg}
		},
	},

	"/compact": {
		Name: "/compact",
		Arg:  "[aggressive|balanced|relaxed]",
		Help: "set auto-compact checkpoint frequency (20K / 32K / 48K)",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "compact", ActionArg: arg}
		},
	},

	"/context": {
		Name: "/context",
		Help: "inspect exact blocks and token budget in the next request",
		Run: func(_ *axon.Agent, _ string) commandResult {
			return commandResult{Action: "context"}
		},
	},

	"/plan": {
		Name: "/plan",
		Help: "show the active goal, verification criteria, and todo plan",
		Run: func(_ *axon.Agent, _ string) commandResult {
			return commandResult{Action: "plan"}
		},
	},

	"/status": {
		Name: "/status",
		Help: "show all active Axon controls, OpenRouter options, and telemetry",
		Run: func(_ *axon.Agent, _ string) commandResult {
			return commandResult{Action: "status"}
		},
	},

	"/theme": {
		Name: "/theme",
		Arg:  "[bordeaux|matcha|prussian|terracotta|espresso|aubergine|slate|obsidian|list]",
		Help: "switch TUI theme (pass 'list' to preview all 8 themes)",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Action: "theme", ActionArg: arg}
		},
	},

	"/pruner": {
		Name: "/pruner",
		Help: "choose the model that decides checkpoints (default: the main model)",
		Run: func(*axon.Agent, string) commandResult {
			return commandResult{SelectPruner: true}
		},
	},

	"/explorer": {
		Name: "/explorer",
		Help: "choose the cheaper, read-only model behind the explore tool, or none",
		Run: func(*axon.Agent, string) commandResult {
			return commandResult{SelectExplorer: true}
		},
	},

	"/switch": {
		Name: "/switch",
		Help: "switch to a different saved session",
		Run: func(*axon.Agent, string) commandResult {
			return commandResult{SelectSession: true}
		},
	},

	"/update": {
		Name: "/update",
		Help: "install the latest axon release, used from the next start",
		Run: func(*axon.Agent, string) commandResult {
			return commandResult{Update: true}
		},
	},

	"/env": {
		Name: "/env",
		Help: "list environment daemons; \"install\" starts one here, \"no\" stops the offer",
		Run: func(_ *axon.Agent, arg string) commandResult {
			return commandResult{Env: arg, EnvSet: true}
		},
	},

	"/quit": {
		Name: "/quit",
		Help: "exit axon",
		Run: func(*axon.Agent, string) commandResult {
			return commandResult{Quit: true}
		},
	},
}

// /help is registered here rather than in the literal above because its
// handler renders that literal, and Go rejects a package-level variable whose
// initialiser refers to itself through a function. Registering it separately
// keeps one entry per command, which listing it by hand in helpText would not.
func init() {
	commands["/help"] = command{
		Name: "/help",
		Help: "list these commands",
		Run: func(*axon.Agent, string) commandResult {
			return commandResult{Notice: helpText()}
		},
	}
}

// aliases are alternate spellings. They are kept out of the table above so
// help output lists each command exactly once.
var aliases = map[string]string{
	"/exit":      "/quit",
	"/q":         "/quit",
	"/?":         "/help",
	"/h":         "/help",
	"/reasoning": "/think",
	"/mentor":    "/brother",
	"/council":   "/brother",
	"/prune":     "/compact",
	"/todos":     "/plan",
	"/goal":      "/plan",
	"/settings":  "/status",
	"/opts":      "/status",
	"/colors":    "/theme",
}

// isCommand reports whether a line should be handled locally rather than sent
// to the model. A bare "/" is not a command — it is someone typing a path.
func isCommand(line string) bool {
	return len(line) > 1 && strings.HasPrefix(line, "/") && !strings.HasPrefix(line, "//")
}

// runCommand dispatches a line already known to be a command.
func runCommand(agent *axon.Agent, line string) commandResult {
	name, arg, _ := strings.Cut(strings.TrimSpace(line), " ")
	name = strings.ToLower(name)

	if target, ok := aliases[name]; ok {
		name = target
	}

	cmd, ok := commands[name]
	if !ok {
		return commandResult{Err: fmt.Errorf("unknown command %s — try /help", name)}
	}

	return cmd.Run(agent, strings.TrimSpace(arg))
}

// helpText renders the command table, sorted so the list is stable between
// runs rather than following Go's map iteration order.
func helpText() string {
	names := make([]string, 0, len(commands))
	for name := range commands {
		names = append(names, name)
	}
	sort.Strings(names)

	var b strings.Builder
	for i, name := range names {
		cmd := commands[name]

		usage := cmd.Name
		if cmd.Arg != "" {
			usage += " " + cmd.Arg
		}

		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%-16s %s", usage, cmd.Help)
	}

	return b.String()
}
