package voice

import (
	"fmt"
	"log"

	"github.com/atakang7/axon/v2/agents/voice/brain"
	axon "github.com/atakang7/axon/v2/runtime"
)

// picked is the axon.yaml this process was started with; "" is the built-in agent.
var picked string

// pickedAgent is who answers. It is read again on every turn, so an edited
// axon.yaml counts from the next sentence.
func pickedAgent() *axon.Manifest {
	path := picked
	if path == "" {
		return brain.DefaultAgent()
	}
	m, err := loadVoiceAgent(path)
	if err != nil {
		log.Printf("%v; the built-in agent answers", err)
		return brain.DefaultAgent()
	}
	return m
}

func loadVoiceAgent(path string) (*axon.Manifest, error) {
	m, err := brain.LoadAgent(path)
	if err != nil {
		return nil, err
	}
	if m.Model.Use != "" && m.Model.Use != "openrouter" {
		return nil, fmt.Errorf("%s: Voice speaks to models over openrouter, not %q", m.Source, m.Model.Use)
	}
	return m, nil
}

// mindModel is the model the agent thinks with.
func mindModel() string {
	if m := pickedAgent().Model.Model; m != "" {
		return m
	}
	return brain.DefaultAgent().Model.Model
}
