// Command axon-terminal is Axon Terminal. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/terminal"
)

func main() { piece.Main(piece.Terminal, terminal.Main) }
