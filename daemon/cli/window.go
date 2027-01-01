package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/internal/autostart"
)

// startWithin bounds how long a window waits for the daemon it started.
const startWithin = 10 * time.Second

// Window opens an agent through this machine's daemon, and starts the daemon
// when none answers. That one only listens to this machine: offering it to
// others stays the user's choice, with axon env install.
func Window(ctx context.Context, ask home.LineAsk) (io.ReadWriteCloser, error) {
	h, err := home.Open("window")
	if err != nil {
		return nil, err
	}
	rw, err := h.Line(ctx, ask)
	if !errors.Is(err, home.ErrNoDaemon) {
		return rw, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if err := autostart.StartDetached([]string{exe, "env", "-listen", home.Addr()}); err != nil {
		return nil, fmt.Errorf("start the axon daemon: %w", err)
	}
	for end := time.Now().Add(startWithin); ; time.Sleep(50 * time.Millisecond) {
		rw, err = h.Line(ctx, ask)
		if !errors.Is(err, home.ErrNoDaemon) || time.Now().After(end) || ctx.Err() != nil {
			return rw, err
		}
	}
}

// Bridge is a window program's stdin and stdout, carried to an agent the
// daemon runs: axon window. With -to and a process id it is one that runs
// already.
func Bridge(args []string) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	ask := home.LineAsk{Dir: dir, Args: args, Env: os.Environ()}
	if len(args) == 2 && args[0] == "-to" {
		if ask.PID, err = strconv.Atoi(args[1]); err != nil || ask.PID <= 0 {
			return fmt.Errorf("%q is no process id", args[1])
		}
	}
	rw, err := Window(context.Background(), ask)
	if err != nil {
		return err
	}
	go func() {
		_, _ = io.Copy(rw, os.Stdin)
		_ = rw.Close()
	}()
	_, _ = io.Copy(os.Stdout, rw)
	return nil
}
