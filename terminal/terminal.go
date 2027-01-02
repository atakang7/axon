// Package terminal is Axon Terminal: an agent, shown in the terminal. The agent
// runs elsewhere. This window starts no work of its own, and closing it ends
// none.
package terminal

import (
	"context"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/terminal/ui"
)

// Version is this build, set by the program that opens the window.
var Version = "dev"

// Launcher is what the program that opens the window does for it.
type Launcher struct {
	// Open gives the line to an agent, and starts the daemon when none runs.
	Open func(context.Context, home.LineAsk) (io.ReadWriteCloser, error)

	Install  func() string                                  // updates Axon now; says how it went
	Watch    func(ctx context.Context, notice func(string)) // updates it until ctx ends; may be nil
	Replaced func(leave func() bool)                        // calls leave when there is a newer Axon to open instead

	Env   func(arg string) string          // answers /env
	Offer func(ctx context.Context) string // what there is to offer this machine, or ""
}

// runUI is ui.Run; a variable so a test can drive the options without a terminal.
var runUI = ui.Run

// resumeEnv names the session a replaced window hands to its successor.
const resumeEnv = "AXON_RESUME_SESSION"

// Run shows an agent in the terminal. args are the flags this window was
// started with, for the agent.
//
// Interrupt is deliberately absent from the signal set: in raw mode Ctrl-C
// arrives as a key, and the UI binds it to cancelling the turn rather than
// killing the process. Only a signal the terminal cannot deliver as a
// keystroke should end the program from outside.
func Run(args []string, with Launcher) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	cwd, _ := os.Getwd()
	resume := os.Getenv(resumeEnv)
	_ = os.Unsetenv(resumeEnv)

	bridge := &ui.Bridge{}
	// A person is watching, and Ctrl-C ends a turn that has lost its way.
	ask := home.LineAsk{Dir: cwd, Args: append([]string{"-watched"}, args...), Env: os.Environ()}
	agent := &remote{ctx: ctx, emit: bridge.Emit, cwd: cwd,
		dial: func(ctx context.Context) (io.ReadWriteCloser, error) { return with.Open(ctx, ask) }}
	if err := openRemote(agent, resume, false); err != nil {
		return err
	}
	defer agent.hangup()

	go func() {
		if offer := with.Offer(ctx); offer != "" {
			bridge.Notice(offer)
		}
	}()
	if with.Watch != nil {
		go with.Watch(ctx, bridge.Notice)
	}
	with.Replaced(func() bool {
		if agent.background() || !bridge.Leave() {
			return false
		}
		_, id := agent.line()
		return os.Setenv(resumeEnv, id) == nil
	})
	return runUI(ctx, bridge, ui.Options{
		Agent: agent, Context: ctx, Version: Version,
		Theme: theme(agent.State().Theme), SaveTheme: saveTheme,
		Update: func() { go func() { bridge.Notice(with.Install()) }() },
		Env:    func(arg string) { go func() { bridge.Notice(with.Env(arg)) }() },
	})
}

func themeFile() string { return filepath.Join(key.Config(), "terminal-theme") }

// theme is the palette picked last, or old, from before Terminal kept its own.
func theme(old string) string {
	if b, err := os.ReadFile(themeFile()); err == nil {
		return strings.TrimSpace(string(b))
	}
	return old
}

func saveTheme(name string) error {
	if err := os.MkdirAll(filepath.Dir(themeFile()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(themeFile(), []byte(name+"\n"), 0o644)
}
