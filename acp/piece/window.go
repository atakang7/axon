package piece

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
)

// startWithin bounds how long a window waits for the daemon it started.
const startWithin = 10 * time.Second

// Open is a line to an agent, through this machine's daemon. It starts the
// daemon when none answers. That one only listens to this machine: offering it
// to others stays the user's choice, with axon env install.
func Open(ctx context.Context, ask home.LineAsk) (io.ReadWriteCloser, error) {
	h, err := home.Open("window")
	if err != nil {
		return nil, err
	}
	rw, err := h.Line(ctx, ask)
	if !errors.Is(err, home.ErrNoDaemon) {
		return rw, err
	}
	if _, err := Start(Launcher, "env", "-listen", home.Addr()); err != nil {
		return nil, fmt.Errorf("start the axon daemon: %w", err)
	}
	for end := time.Now().Add(startWithin); ; time.Sleep(50 * time.Millisecond) {
		rw, err = h.Line(ctx, ask)
		if !errors.Is(err, home.ErrNoDaemon) || time.Now().After(end) || ctx.Err() != nil {
			return rw, err
		}
	}
}
