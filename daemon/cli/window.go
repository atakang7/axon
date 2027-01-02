package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/piece"
)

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
	rw, err := piece.Open(context.Background(), ask)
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
