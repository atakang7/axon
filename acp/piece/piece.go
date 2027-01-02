// Package piece is what every program of Axon has in common: where the others
// are, which version it is, and how it makes way for a newer one.
//
// The launcher, axon, lies beside the others: axon-coder, axon-daemon and so
// on. It gets the ones you use, updates them, and starts them.
package piece

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
)

// The programs beside the launcher.
const (
	Launcher   = ""
	Chrome     = "chrome"
	Coder      = "coder"
	Daemon     = "daemon"
	Mobile     = "mobile"
	PCHelper   = "pc-helper"
	Terminal   = "terminal"
	Voice      = "voice"
	VoiceAgent = "voice-agent"
)

// All are the programs a release has beside the launcher.
var All = []string{Chrome, Coder, Daemon, Mobile, PCHelper, Terminal, Voice, VoiceAgent}

// Build metadata, injected at link time by scripts/ship.sh. Renaming one does
// not break the build, it silently stops being set: change them together.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// A `go install …@vX` build has no such flags, but names its module's version.
func init() {
	if Version != "dev" {
		return
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		Version = bi.Main.Version
	}
}

// Name is how this program calls itself when asked for its version.
var Name = "axon"

// Line is what every program answers to -version.
func Line() string { return fmt.Sprintf("%s %s (%s, built %s)", Name, Version, Commit, Date) }

// Become starts the program at exe in this one's place, apart from it.
func Become(exe string) error { return become(exe, os.Args[1:], false) }

// KeptEnv is set by the launcher when it stays to start the program again.
const KeptEnv = "AXON_KEPT"

// What a program's exit code tells the launcher that keeps it.
const (
	ExitUsage = 64 // it was asked wrongly, so asking again is no use
	ExitAgain = 75 // it made way for its newer version
)

// ErrUsage marks an error in how the program was called.
var ErrUsage = errors.New("usage")

// Path is where the program called name lies beside the one at exe.
func Path(exe, name string) string {
	file := "axon"
	if name != Launcher {
		file += "-" + name
	}
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	return filepath.Join(filepath.Dir(exe), file)
}

// Plays names the programs this one plays itself. Only tests have any.
var Plays []string

// Program is how to start the program called name: the file, and the first
// arguments it needs. One that is not here yet is the launcher's to get.
func Program(name string) (exe string, args []string, err error) {
	self, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	if at := Path(self, name); isFile(at) {
		return at, nil, nil
	}
	if name != Launcher {
		args = []string{name}
	}
	if at := Path(self, Launcher); isFile(at) {
		return at, args, nil
	}
	if slices.Contains(Plays, name) {
		return self, args, nil
	}
	return "", nil, fmt.Errorf("the axon program is not in %s: install Axon again", filepath.Dir(self))
}

// Helper is Program for one this program can do without: it is here, or got
// now, or there is an error and the work goes on without it.
func Helper(name string) (exe string, args []string, err error) {
	gettingHelper.Lock()
	defer gettingHelper.Unlock()
	if err := noHelper[name]; err != nil {
		return "", nil, err // it was said once
	}
	self, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	if !isFile(Path(self, name)) && !slices.Contains(Plays, name) {
		if _, err := Ask(context.Background(), Launcher, "get", name); err != nil {
			err = fmt.Errorf("going on without axon-%s: %w", name, err)
			fmt.Fprintf(os.Stderr, "axon: %v\n", err)
			noHelper[name] = err
			return "", nil, err
		}
	}
	return Program(name)
}

var (
	gettingHelper sync.Mutex
	noHelper      = map[string]error{}
)

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// Command starts the program called name with args, tied to ctx.
func Command(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	exe, first, err := Program(name)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, append(first, args...)...)
	hide(cmd)
	return cmd, nil
}

// Ask runs the program called name and returns what it printed. Its error is
// what it said on stderr.
func Ask(ctx context.Context, name string, args ...string) (string, error) {
	cmd, err := Command(ctx, name, args...)
	if err != nil {
		return "", err
	}
	var said, wrong strings.Builder
	cmd.Stdout, cmd.Stderr = &said, &wrong
	if err := cmd.Run(); err != nil {
		if text := strings.TrimSpace(wrong.String()); text != "" {
			err = errors.New(strings.TrimPrefix(text, "axon: "))
		}
		return "", err
	}
	return strings.TrimSpace(said.String()), nil
}

// Start starts the program called name so that it outlives this one.
func Start(name string, args ...string) (*os.Process, error) {
	exe, first, err := Program(name)
	if err != nil {
		return nil, err
	}
	return StartFile(exe, append(first, args...)...)
}

// StartFile is Start for a file.
func StartFile(exe string, args ...string) (*os.Process, error) {
	var err error
	for _, apart := range []func(*exec.Cmd){detach, detachInJob} {
		cmd := exec.Command(exe, args...)
		apart(cmd)
		if err = cmd.Start(); err == nil {
			return cmd.Process, nil
		}
	}
	return nil, err
}

// Main is the main function of the program called name.
func Main(name string, run func(args []string) error) {
	if len(os.Args) == 2 && (os.Args[1] == "-version" || os.Args[1] == "--version") {
		fmt.Println(Line())
		return
	}
	os.Exit(Run(name, os.Args[1:], run))
}

// Run runs the program called name, and is its exit code.
func Run(name string, args []string, run func(args []string) error) int {
	kept := os.Getenv(KeptEnv) == "1"
	_ = os.Unsetenv(KeptEnv) // not for what this program starts
	exe, err := os.Executable()
	if err == nil && isFile(Path(exe, name)) {
		go Watch(context.Background(), exe)
	}
	err = run(args)
	var ended *exec.ExitError
	switch {
	case err == nil && Next() != "":
		if kept {
			return ExitAgain
		}
		if err := become(Next(), args, name != Voice); err != nil {
			fmt.Fprintf(os.Stderr, "axon: the new axon did not start, run it again: %v\n", err)
			return 1
		}
		return 0
	case err == nil, errors.Is(err, flag.ErrHelp): // the flags were printed
		return 0
	case errors.As(err, &ended) && ended.ExitCode() > 0:
		return ended.ExitCode() // it has said why
	case kept:
		fmt.Fprintf(os.Stderr, "axon %s stopped: %v\n", name, err)
	default:
		fmt.Fprintf(os.Stderr, "axon: %s\n", strings.TrimPrefix(err.Error(), "axon: "))
	}
	if errors.Is(err, ErrUsage) {
		return ExitUsage
	}
	return 1
}

// become puts exe in this program's place. Windows has no way to, so there it
// is started: in the same terminal when here, or else apart from it.
func become(exe string, args []string, here bool) error {
	_ = syscall.Exec(exe, append([]string{exe}, args...), os.Environ())
	if !here {
		_, err := StartFile(exe, args...)
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var ended *exec.ExitError
	if errors.As(err, &ended) {
		os.Exit(ended.ExitCode())
	}
	return err
}
