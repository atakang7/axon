// Command axon-voice-agent is the agent Axon Voice speaks with. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/agents/voice"
)

func main() { piece.Main(piece.VoiceAgent, voice.Run) }
