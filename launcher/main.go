// Package launcher is the axon command. It gets the programs Axon is made of, keeps
// them new, and opens the one you ask for:
//
//	axon ──▶ axon-terminal, axon-coder, axon-daemon, axon-voice, …
//
// They lie beside it, and it knows nothing of what is in them.
package launcher

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/atakang7/axon/acp/piece"
)

// Main is the axon command.
func Main() {
	err := Run()
	var ended *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ended) && ended.ExitCode() > 0:
		Exit(ended.ExitCode()) // it has said why
	default:
		fmt.Fprintf(os.Stderr, "axon: %v\n", err)
		Exit(1)
	}
}

// Exit is os.Exit; a variable so a test can run Main without ending.
var Exit = os.Exit

const commandList = `axon            start in this folder
axon <command>  allow, chrome, context, costmap, env, get, help, hub, key, log, login,
                memory, mobile, pc-helper, stats, timemap, tools, update, version,
                voice, who, window, world`

// own are the words the launcher answers itself.
var own = map[string]func(args []string) error{
	"get":    getCmd,
	"help":   helpCmd,
	"log":    logCmd,
	"login":  loginCmd,
	"update": updateCmd,
}

// words are the commands of the other programs, and whose each is.
var words = map[string]string{
	"allow": piece.Daemon, "env": piece.Daemon, "hub": piece.Daemon, "key": piece.Daemon,
	"tools": piece.Daemon, "who": piece.Daemon, "window": piece.Daemon,

	"context": piece.Coder, "costmap": piece.Coder, "memory": piece.Coder, "sessions-put": piece.Coder,
	"sink-put": piece.Coder, "stats": piece.Coder, "timemap": piece.Coder, "world": piece.Coder,
}

// Run does what the command line says.
func Run() error {
	cleanupOldBinary()
	args := os.Args[1:]
	if len(args) > 0 {
		word, rest := args[0], args[1:]
		switch word {
		case "version", "-version", "--version":
			fmt.Println(piece.Line())
			return nil
		case "-h", "-help", "--help":
			word = "help"
		}
		if do, ok := own[word]; ok {
			return do(rest)
		}
		switch {
		case word == "env" && !isOrder(rest):
			return keep(piece.Daemon, args, true)
		case word == piece.Voice && slices.Contains(rest, "-fg") && os.Getenv(piece.KeptEnv) == "": // the kept one comes by here in tests
			return keep(piece.Voice, rest, false)
		case word == "agent" && len(rest) > 0 && slices.Contains(piece.All, rest[0]+"-agent"):
			return open(rest[0]+"-agent", rest[1:])
		case words[word] != "":
			return open(words[word], args)
		case slices.Contains(piece.All, word):
			return open(word, rest)
		case !strings.HasPrefix(word, "-"):
			// Dropping it silently would start something the user did not ask for.
			return fmt.Errorf("unknown command %q; to run one prompt: axon -prompt \"...\"\n%s", strings.Join(args, " "), commandList)
		}
	}
	startAutoUpdate()
	return open(opens(args), args)
}

// isOrder says whether the daemon is told something, not started.
func isOrder(args []string) bool { return len(args) > 0 && !strings.HasPrefix(args[0], "-") }

// opens is the program flags alone are for: an agent when another program talks
// to it, and Terminal when a person does.
func opens(args []string) string {
	for _, a := range args {
		switch strings.TrimLeft(a, "-") {
		case "acp", "stdio", "worker":
			return piece.Coder
		}
	}
	return piece.Terminal
}

// Inside are programs this one plays itself. Only tests have any.
var Inside = map[string]func(args []string) error{}

// open gives this program's place to the one called name.
func open(name string, args []string) error {
	if play := Inside[name]; play != nil {
		if os.Getenv(piece.KeptEnv) == "1" {
			Exit(piece.Run(name, args, play))
			return nil
		}
		return play(args)
	}
	names := []string{name}
	if name == piece.Terminal {
		// It needs one right away, and can't ask for it while an old axon tries
		// this one: then the axon beside it is still the old one.
		names = append(names, piece.Coder)
	}
	at, errs := make([]string, len(names)), make([]error, len(names))
	each(names, func(i int, name string) { at[i], errs[i] = ensure(name) })
	if errs[0] != nil {
		return errs[0]
	}
	return follow(at[0], args)
}

func helpCmd([]string) error {
	fmt.Println(commandList)
	return open(piece.Coder, []string{"help"})
}
