// Command axon-daemon is this machine's daemon, and the commands that speak with it. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/acp/piece"
	"github.com/atakang7/axon/daemon/cli"
)

func main() { piece.Main(piece.Daemon, cli.Main) }
