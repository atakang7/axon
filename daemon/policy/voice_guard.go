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

// DesktopManifest returns the standard manifest for Axon Desktop: full window
// control (read, send, approve, settings), matching Axon Mobile.
func DesktopManifest() hub.Manifest {
	return hub.Manifest{
		Kind: hub.KindApp,
		Name: "desktop",
		Can:  []string{"read", "send", "approve", "settings"},
	}
}

// AppManifest is what one of axon's own windows may do before you change it.
// A window axon does not know only reads.
func AppManifest(name string) hub.Manifest {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "voice":
		return VoiceManifest()
	case "mobile":
		return hub.Manifest{Kind: hub.KindApp, Name: "mobile", Can: []string{"read", "send", "approve", "settings"}}
	case "desktop":
		return DesktopManifest()
	}
	return hub.Manifest{Kind: hub.KindApp, Name: name, Can: []string{"read"}}
}

// MachineManifest is what every machine starts with: the internet is open, its
// own files, shell and agents ask.
func MachineManifest(name string) hub.Manifest {
	return hub.Manifest{
		Kind:  hub.KindMachine,
		Name:  name,
		Rules: map[string]string{"internet": "free", "devices": "ask", "outside": "ask"},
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
