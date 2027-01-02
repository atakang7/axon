// Command axon-voice is Axon Voice. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/acp/piece"
	"github.com/atakang7/axon/apps/voice"
)

func main() { piece.Main(piece.Voice, voice.Main) }
