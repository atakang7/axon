// Command axon-coder is Coder, the agent that works on your code. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/acp/piece"
	"github.com/atakang7/axon/agents/coder/cli"
)

func main() { piece.Main(piece.Coder, cli.Run) }
