// Command axon-node runs a standalone remote compute node daemon for Axon.
// It is thin wiring over internal/config, internal/node, and plug/tailscale.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/env"
	"github.com/atakang7/axon/v2/env/client"
	"github.com/atakang7/axon/v2/env/node"
	"github.com/atakang7/axon/v2/plug/tailscale"
	"github.com/atakang7/axon/v2/voice/desk"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "axon-node: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	envCfg := config.LoadEnv()
	host, _ := os.Hostname()
	cwd, _ := os.Getwd()

	var (
		name         = flag.String("name", host, "node name announced to peers")
		folder       = flag.String("folder", cwd, "default working folder for commands")
		mountDir     = flag.String("mount-dir", "", "directory where remote shares are mounted")
		listen       = flag.String("listen", fmt.Sprintf("0.0.0.0:%d", client.Port), "listen address")
		useTailscale = flag.Bool("tailscale", true, "trust peers authenticated on the Tailscale mesh")
	)
	flag.Parse()

	auth := node.ChainAuth{
		node.TokenAuth{Token: envCfg.EnvToken, AllowLoopback: true},
	}
	if *useTailscale {
		auth = append(auth, tailscale.Auth{WhoIs: tailscale.WhoIs})
	}

	d := &env.Daemon{
		Name:          *name,
		Token:         envCfg.EnvToken,
		Folder:        *folder,
		MountDir:      *mountDir,
		Desktop:       desk.HasDesktop(),
		Authenticator: auth,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Fprintf(os.Stderr, "axon-node %q listening on %s (folder %s, tailscale=%v)\n", d.Name, *listen, d.Folder, *useTailscale)
	return env.Serve(ctx, d, *listen)
}
