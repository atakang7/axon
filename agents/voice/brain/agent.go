package brain

import (
	"embed"
	"fmt"
	"sync"

	"github.com/atakang7/axon/v2/agents/voice/desk"
	"github.com/atakang7/axon/v2/agents/voice/tools"
	axon "github.com/atakang7/axon/v2/runtime"
)

//go:embed agent
var agentFS embed.FS

// DefaultAgent is the agent behind Voice until the user picks another.
var DefaultAgent = sync.OnceValue(func() *axon.Manifest {
	m, err := axon.LoadManifestFS(agentFS, "agent/axon.yaml")
	if err != nil {
		panic(err) // it is part of the program
	}
	return m
})

// LoadAgent reads the axon.yaml of an agent to put behind Voice. Voice may only
// read and send, so an agent that wants more than Voice offers is refused.
func LoadAgent(path string) (*axon.Manifest, error) {
	m, err := axon.LoadManifest(path)
	if err != nil {
		return nil, err
	}
	offered := map[string]bool{}
	for _, name := range Offers() {
		offered[name] = true
	}
	for _, t := range m.Tools {
		if t.Enabled && !offered[t.Name] {
			return nil, fmt.Errorf("%s:%d: Voice only reads and sends, it has no %q tool; let it send that work to another agent", m.Source, t.Line, t.Name)
		}
	}
	if len(m.MCPServers) > 0 {
		return nil, fmt.Errorf("%s: Voice only reads and sends, it starts no MCP servers", m.Source)
	}
	return m, nil
}

// Offers names every tool an agent behind Voice can list.
func Offers() []string {
	all := (&Brain{Desk: &desk.Toolset{}, Fleet: &tools.Coordinator{}}).Tools()
	names := make([]string, len(all))
	for i, t := range all {
		names[i] = t.Function.Name
	}
	return names
}

func (b *Brain) agent() *axon.Manifest {
	if b.Agent != nil {
		return b.Agent()
	}
	return DefaultAgent()
}
