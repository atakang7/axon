// Command axon-pc-helper does jobs on this PC's screen. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/tools/pchelper"
)

func main() { piece.Main(piece.PCHelper, pchelper.Run) }
