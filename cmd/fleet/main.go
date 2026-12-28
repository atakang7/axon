// Command fleet is your agents on all your machines. `axon` is one agent.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/fleet"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	local := &control.HTTPClient{BaseURL: "http://" + axon.LocalEnvAddr(), Token: axon.String("AXON_ENVD_TOKEN")}
	if err := fleet.Command(ctx, local, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fleet:", err)
		os.Exit(1)
	}
}
