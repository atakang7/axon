package launcher

import (
	"fmt"

	"github.com/atakang7/axon/launcher/autostart"
)

func atLogin(on, name string, args []string) (string, error) {
	specs := map[string]autostart.Spec{"env": autostart.EnvSpec, "voice": autostart.VoiceSpec}
	spec, known := specs[name]
	if !known {
		return "", errLogin
	}
	switch on {
	case "off":
		return autostart.RemoveSpec(spec)
	case "on":
		exe, err := executable()
		if err != nil {
			return "", fmt.Errorf("cannot find this axon program: %w", err)
		}
		return autostart.InstallSpec(spec, append([]string{exe, name}, args...), name == "env")
	}
	return "", errLogin
}
