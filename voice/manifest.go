package voice

import (
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/policy"
)

// PCHelperAgent is the manifest-governed agent that performs desktop actions
// when Voice delegates a request ("outside: ask").
const PCHelperAgent = "pc-helper"

// Manifest returns Axon Voice's declared least-privilege manifest: read and send only.
func Manifest() hub.Manifest {
	return policy.VoiceManifest()
}
