package voice

import (
	"fmt"
	"path/filepath"

	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice/brain"
)

// pickedAgent is the agent behind the window. It is read again on every turn,
// so a new pick or an edited axon.yaml counts from the next sentence.
func pickedAgent() *axon.Manifest {
	path := loadVoicePrefs().Agent
	if path == "" {
		return brain.DefaultAgent()
	}
	m, err := loadVoiceAgent(path)
	if err != nil {
		fmt.Printf("axon voice: %v; the built-in agent answers\n", err)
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

// pickAgent puts the agent of an axon.yaml behind Voice; "default" goes back to
// the built-in one.
func pickAgent(path string) error {
	p := loadVoicePrefs()
	p.Agent = ""
	name := brain.DefaultAgent().Name
	if path != "default" {
		full, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		m, err := loadVoiceAgent(full)
		if err != nil {
			return err
		}
		p.Agent, name = full, m.Name
	}
	if err := saveVoicePrefs(p); err != nil {
		return err
	}
	fmt.Printf("%s is behind Voice from your next sentence on.\n", name)
	return nil
}

// mindModel is the model the agent thinks with.
func mindModel() string {
	if m := pickedAgent().Model.Model; m != "" {
		return m
	}
	return brain.DefaultAgent().Model.Model
}
