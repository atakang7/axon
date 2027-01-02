package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/acp/secrets"
	"github.com/atakang7/axon/v2/cmd/axon/proglog"
)

const (
	againAfter = time.Second     // after a program ended by itself
	endsWithin = 5 * time.Second // asked to end, a program gets this long
)

// keep runs a program nobody watches, writes what it says to its log, and
// starts it again when it made way for its newer version. With always it is
// started again however it ended.
//
// This is also the one place that takes new releases while Axon runs: the
// daemon is kept, and nothing of Axon runs without it.
func keep(name string, args []string, always bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	said := io.Writer(os.Stderr)
	if file, err := proglog.Open(name, secrets.Cleaner(credentials())); err != nil {
		log.Printf("no log file: %v", err)
	} else {
		said = io.MultiWriter(file, lenient{os.Stderr}) // a program without a window may have no stderr
	}
	log.SetOutput(said)

	if self, err := executable(); err == nil && inside[name] == nil {
		// A newer launcher brings the others to its version, so the kept one
		// makes way, and then this one does.
		piece.OnReplaced(func() bool {
			if out, err := exec.Command(self, "get").CombinedOutput(); err != nil {
				log.Printf("axon get: %v %s", err, out)
			}
			return true
		})
		go piece.Watch(ctx, self)
		if name == piece.Daemon {
			go installReleases(ctx, func(line string) { log.Print(line) })
		}
	}
	for {
		err := runKept(ctx, name, args, said)
		if ctx.Err() != nil {
			return nil
		}
		if next := piece.Next(); next != "" {
			return startApart(next)
		}
		var ended *exec.ExitError
		code := 0
		if errors.As(err, &ended) {
			code = ended.ExitCode()
		}
		switch {
		case code == piece.ExitAgain:
			continue
		case code == piece.ExitUsage, !always:
			return err
		}
		log.Printf("axon %s stopped (%v); restarting", name, err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(againAfter):
		}
	}
}

func runKept(ctx context.Context, name string, args []string, said io.Writer) error {
	exe, err := "", error(nil)
	if inside[name] != nil {
		exe, err = os.Executable()
		args = append([]string{name}, args...)
	} else {
		exe, err = ensure(name)
	}
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = append(os.Environ(), piece.KeptEnv+"=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, said
	cmd.Cancel = func() error { return askToEnd(cmd) }
	cmd.WaitDelay = endsWithin // also for a pipe something it started still holds
	return cmd.Run()
}

// startApart puts the program at exe in this one's place, or starts it apart
// from it on Windows.
func startApart(exe string) error {
	_ = syscall.Exec(exe, append([]string{exe}, os.Args[1:]...), os.Environ())
	_, err := piece.StartFile(exe, os.Args[1:]...)
	return err
}

// lenient is a writer whose trouble is nobody else's.
type lenient struct{ w io.Writer }

func (l lenient) Write(p []byte) (int, error) { _, _ = l.w.Write(p); return len(p), nil }

// logCmd shows why the daemon or Voice was unwell.
func logCmd([]string) error { return proglog.Show(os.Stdout) }

// credentials is the file with your keys: $AXON_ENV, else beside the settings.
func credentials() string {
	if path := os.Getenv("AXON_ENV"); path != "" {
		return path
	}
	return filepath.Join(key.Config(), ".env")
}

var errLogin = errors.New("usage: axon login on|off env|voice [args]")

// loginCmd has the daemon or Voice start at every login, or not any more, and
// prints where that is kept: nothing when there was nothing to undo.
func loginCmd(args []string) error {
	if len(args) < 2 {
		return errLogin
	}
	where, err := atLogin(args[0], args[1], args[2:])
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		fmt.Println(where)
	}
	return err
}
