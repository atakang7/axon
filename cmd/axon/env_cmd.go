package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/atakang7/axon/v2"
)

// runEnvDaemon is `axon env`: serve this machine to axon sessions elsewhere.
//
//	AXON_ENVD_TOKEN=… axon env [-name pc] [-listen 0.0.0.0:19336]
func runEnvDaemon(args []string) error {
	host, _ := os.Hostname()
	fs := flag.NewFlagSet("env", flag.ContinueOnError)
	name := fs.String("name", firstNonEmpty(axon.String("AXON_ENV_NAME"), strings.ToLower(host)), "name this machine announces")
	listen := fs.String("listen", firstNonEmpty(axon.String("AXON_ENV_LISTEN"), fmt.Sprintf("0.0.0.0:%d", axon.EnvPort)), "address to listen on")
	root := fs.String("root", axon.String("AXON_ENV_ROOT"), "where shares are mounted (default ~/axon-share)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	d := &axon.EnvDaemon{Name: *name, Token: axon.String("AXON_ENVD_TOKEN"), Root: *root}
	fmt.Fprintf(os.Stderr, "axon env %q on %s\n", d.Name, *listen)
	return axon.ServeEnv(ctx, d, *listen)
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
