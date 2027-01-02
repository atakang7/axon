package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/acp/walls"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/tools"
)

// Tools is `axon tools`: the tools for your other machines, as an MCP server on
// its input and output. Any agent that speaks MCP can use it.
func Tools(args []string, version string) error {
	fs := flag.NewFlagSet("tools", flag.ContinueOnError)
	agent := fs.String("agent", "agent", "the agent it works for, as the other machines see it")
	dir := fs.String("dir", "", "the project folder (default: this one)")
	said := fs.String("walls", "", "JSON: the folders that agent may use (default: all)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		*dir = wd
	}
	var bounds *walls.Walls
	if *said != "" {
		bounds = &walls.Walls{}
		if err := json.Unmarshal([]byte(*said), bounds); err != nil {
			return fmt.Errorf("-walls: %w", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	envs := client.Find(ctx, client.As(key.Agent, *agent), *dir)
	if envs != nil {
		envs.Allow = bounds.Allow
	}
	return tools.Serve(ctx, os.Stdin, os.Stdout, version, tools.Tools(envs))
}
