// Command axon-voice-agent is the agent Axon Voice speaks with. The launcher, axon, opens it.
package main

import (
	"github.com/atakang7/axon/acp/piece"
	"github.com/atakang7/axon/agents/voice"
)

func main() { piece.Main(piece.VoiceAgent, voice.Run) }
