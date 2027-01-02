// Command axon-voice is Axon Voice. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/voice"
)

func main() { piece.Main(piece.Voice, voice.Main) }
