// Command axon-terminal is Axon Terminal. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/acp/piece"
	"github.com/atakang7/axon/apps/terminal"
)

func main() { piece.Main(piece.Terminal, terminal.Main) }
