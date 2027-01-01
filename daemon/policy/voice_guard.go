package policy

import (
	"fmt"
	"strings"

	"github.com/atakang7/axon/v2/daemon/hub"
)

// VoiceManifest returns the standard least-privilege manifest for Axon Voice:
// it may only read status and send messages, never exec, approve, or change settings.
func VoiceManifest() hub.Manifest {
	return hub.Manifest{
		Kind: hub.KindApp,
		Name: "voice",
		Can:  []string{"read", "send"},
	}
}

// PCHelperManifest returns the standard manifest for the pc-helper agent that
// performs desktop actions on behalf of Voice or Mobile with outside: ask.
func PCHelperManifest() hub.Manifest {
	return hub.Manifest{
		Kind: hub.KindAgent,
		Name: "pc-helper",
		Rules: map[string]string{
			"internet": "free",
			"outside":  "ask",
		},
	}
}

// HubMachineManifest returns a Hub machine's manifest whose outside door never opens.
func HubMachineManifest(name string) hub.Manifest {
	return hub.Manifest{
		Kind: hub.KindMachine,
		Name: name,
		Rules: map[string]string{
			"internet": "free",
			"outside":  "never",
			"devices":  "never",
		},
	}
}

// CheckAppAction enforces an app manifest's Can list on the daemon side.
// Any action not explicitly listed in app.Can (for example "exec", "approve",
// or "settings" when app.Can is only ["read", "send"]) is refused.
func CheckAppAction(app hub.Manifest, action string) error {
	act := strings.ToLower(strings.TrimSpace(action))
	if app.Kind != hub.KindApp && app.Kind != hub.KindMachine {
		return fmt.Errorf("%w: %s is not an app or machine", ErrDenied, app.Name)
	}
	if !app.HasCapability(act) {
		return fmt.Errorf("%w: %s manifest does not grant %q", ErrDenied, app.Name, act)
	}
	return nil
}
